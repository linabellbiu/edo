package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"edo/internal/cache"
	"edo/internal/model"

	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
)

var (
	ErrRuntimeControlInvalid   = errors.New("Kubernetes 运行控制参数无效")
	ErrRuntimeResourceMissing  = errors.New("Kubernetes 工作负载不存在")
	ErrRuntimeControlFailed    = errors.New("Kubernetes 工作负载操作失败")
	ErrRuntimeStateUnavailable = errors.New("Kubernetes 工作负载状态不可用")
)

const stoppedReplicasAnnotation = "edo.io/stopped-replicas"
const restartedAtAnnotation = "edo.io/restarted-at"

type RuntimeState struct {
	Kind                string                   `json:"kind"`
	Name                string                   `json:"name"`
	Namespace           string                   `json:"namespace"`
	State               string                   `json:"state"`
	Running             bool                     `json:"running"`
	Replicas            int32                    `json:"replicas"`
	ReadyReplicas       int32                    `json:"ready_replicas"`
	AvailableReplicas   int32                    `json:"available_replicas"`
	UnavailableReplicas int32                    `json:"unavailable_replicas"`
	ObservationScope    string                   `json:"-"`
	UsageReadable       bool                     `json:"-"`
	UsagePending        bool                     `json:"-"`
	UsageSample         model.RuntimeUsageSample `json:"-"`
}

func (s *Service) DeploymentRuntimeState(ctx context.Context, clusterID, namespace, name string) (RuntimeState, error) {
	namespace, err := normalizeNamespace(namespace)
	if err != nil || strings.TrimSpace(clusterID) == "" || strings.TrimSpace(name) == "" {
		return RuntimeState{}, ErrRuntimeControlInvalid
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, clusterID, "deployments", namespace, "read", false)
	if err != nil {
		return RuntimeState{}, err
	}
	current, err := query.typed.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return RuntimeState{}, fmt.Errorf("%w: %w", ErrRuntimeResourceMissing, err)
	}
	return deploymentRuntimeState(current), nil
}

// DeploymentObservationScope 在读取历史状态前重新核对具名工作负载的读取授权以及集群连接身份。
func (s *Service) DeploymentObservationScope(ctx context.Context, clusterID, namespace, name string) (string, error) {
	if len(validation.IsDNS1123Subdomain(name)) != 0 {
		return "", ErrInvalidResource
	}
	ctx, q, err := s.authorizeResourceOperation(WithInventoryRead(ctx), clusterID, "deployments", namespace, "read", false)
	if err != nil {
		return "", err
	}
	def, _ := ResourceType("deployments")
	if err := s.reviewCachedAuthorization(ctx, q, []authorizationv1.ResourceAttributes{inventoryAttributes(def, namespace, name, "get")}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", q.connectionVersion), nil
}

func (s *Service) CachedDeploymentState(ctx context.Context, clusterID, namespace, name, expectedUID string) (*RuntimeState, cache.SnapshotStatus, error) {
	ctx = WithInventoryRead(ctx)
	if !s.inventoryRead(ctx) {
		return nil, cache.SnapshotStatus{State: cache.SnapshotPending}, nil
	}
	if len(validation.IsDNS1123Subdomain(name)) != 0 {
		return nil, cache.SnapshotStatus{}, ErrInvalidResource
	}
	ctx, q, err := s.authorizeResourceOperation(ctx, clusterID, "deployments", namespace, "read", false)
	if err != nil {
		return nil, cache.SnapshotStatus{}, err
	}
	def, _ := ResourceType("deployments")
	object, err := s.inventoryGet(ctx, q, def, namespace, name)
	if errors.Is(err, ErrInventoryPending) {
		return nil, cache.SnapshotStatus{State: cache.SnapshotPending}, nil
	}
	if err != nil {
		return nil, cache.SnapshotStatus{}, resourceError("deployments", err)
	}
	var deployment appsv1.Deployment
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &deployment); err != nil {
		return nil, cache.SnapshotStatus{}, fmt.Errorf("解析 Kubernetes 部署缓存失败: %w", err)
	}
	if expectedUID != "" && string(deployment.UID) != expectedUID {
		return nil, cache.SnapshotStatus{}, ErrResourceConflict
	}
	at, stale := InventoryReadStatus(ctx)
	status := cache.SnapshotStatus{State: cache.SnapshotOK}
	if !at.IsZero() {
		status.CollectedAt = &at
	}
	state := deploymentRuntimeState(&deployment)
	state.ObservationScope = fmt.Sprintf("%x", q.connectionVersion)
	if stale {
		status.State = cache.SnapshotStale
	}
	if expectedUID != "" && state.Replicas > 0 {
		s.deploymentUsage(ctx, q, &deployment, &state)
	}
	return &state, status, nil
}

func (s *Service) ControlDeployment(
	ctx context.Context,
	clusterID, namespace, name, action string,
	replicas int32,
	timeout time.Duration,
) (RuntimeState, error) {
	namespace, err := normalizeNamespace(namespace)
	if err != nil || strings.TrimSpace(clusterID) == "" || strings.TrimSpace(name) == "" ||
		(action != "restart" && action != "stop" && action != "scale") || replicas < 0 || replicas > 1000 ||
		timeout < 30*time.Second || timeout > time.Hour {
		return RuntimeState{}, ErrRuntimeControlInvalid
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, clusterID, "deployments", namespace, "execute", false)
	if err != nil {
		return RuntimeState{}, err
	}
	clientset := query.typed
	var generation int64
	var desired int32
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := clientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if !(ResourceIdentity{UID: string(current.UID), ResourceVersion: current.ResourceVersion}).valid() {
			return ErrResourceConflict
		}
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		currentReplicas := int32(1)
		if current.Spec.Replicas != nil {
			currentReplicas = *current.Spec.Replicas
		}
		switch action {
		case "stop":
			if currentReplicas > 0 {
				current.Annotations[stoppedReplicasAnnotation] = strconv.FormatInt(int64(currentReplicas), 10)
			}
			desired = 0
		case "restart":
			desired = currentReplicas
			if desired == 0 {
				desired = 1
				if saved, parseErr := strconv.ParseInt(current.Annotations[stoppedReplicasAnnotation], 10, 32); parseErr == nil && saved > 0 && saved <= 1000 {
					desired = int32(saved)
				}
			}
			delete(current.Annotations, stoppedReplicasAnnotation)
			if current.Spec.Template.Annotations == nil {
				current.Spec.Template.Annotations = map[string]string{}
			}
			// 修改 Pod 模板才会创建新的 ReplicaSet；只改 Deployment 元数据不会触发滚动重启。
			current.Spec.Template.Annotations[restartedAtAnnotation] = time.Now().UTC().Format(time.RFC3339Nano)
		case "scale":
			desired = replicas
			if desired == 0 && currentReplicas > 0 {
				current.Annotations[stoppedReplicasAnnotation] = strconv.FormatInt(int64(currentReplicas), 10)
			} else if desired > 0 {
				delete(current.Annotations, stoppedReplicasAnnotation)
			}
		}
		// Execute authorizes these reviewed fields, rather than an unrestricted
		// Deployment update. Native execute grants patch for this narrow action.
		annotations := map[string]any{}
		if value, exists := current.Annotations[stoppedReplicasAnnotation]; exists {
			annotations[stoppedReplicasAnnotation] = value
		} else if action == "restart" || action == "scale" && desired > 0 {
			annotations[stoppedReplicasAnnotation] = nil
		}
		metadata := map[string]any{"uid": string(current.UID), "resourceVersion": current.ResourceVersion}
		if len(annotations) > 0 {
			metadata["annotations"] = annotations
		}
		spec := map[string]any{"replicas": desired}
		if action == "restart" {
			spec["template"] = map[string]any{"metadata": map[string]any{"annotations": map[string]any{restartedAtAnnotation: current.Spec.Template.Annotations[restartedAtAnnotation]}}}
		}
		patch, err := json.Marshal(map[string]any{"metadata": metadata, "spec": spec})
		if err != nil {
			return err
		}
		updated, err := clientset.AppsV1().Deployments(namespace).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: "edo"})
		if err == nil {
			generation = updated.Generation
		}
		return err
	})
	if err != nil {
		return RuntimeState{}, fmt.Errorf("%w: %w", ErrRuntimeControlFailed, err)
	}

	waitContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var lastState RuntimeState
	var lastReadErr error
	err = wait.PollUntilContextTimeout(waitContext, time.Second, timeout, true, func(pollContext context.Context) (bool, error) {
		current, err := clientset.AppsV1().Deployments(namespace).Get(pollContext, name, metav1.GetOptions{})
		if err != nil {
			if errors.Is(err, ErrRBACForbidden) || errors.Is(err, ErrRBACSyncPending) {
				return false, err
			}
			lastReadErr = err
			return false, nil
		}
		lastReadErr = nil
		lastState = deploymentRuntimeState(current)
		observed := current.Status.ObservedGeneration >= generation
		if desired == 0 {
			return observed && current.Status.ReadyReplicas == 0 && current.Status.AvailableReplicas == 0, nil
		}
		return observed && current.Status.UpdatedReplicas >= desired && current.Status.ReadyReplicas >= desired &&
			current.Status.AvailableReplicas >= desired && current.Status.UnavailableReplicas == 0, nil
	})
	if err != nil {
		if lastReadErr != nil {
			return RuntimeState{}, fmt.Errorf("%w: %w", ErrRuntimeStateUnavailable, lastReadErr)
		}
		return RuntimeState{}, fmt.Errorf("%w: %w", ErrRuntimeControlFailed, err)
	}
	return lastState, nil
}

func deploymentRuntimeState(deployment *appsv1.Deployment) RuntimeState {
	desired := int32(1)
	if deployment.Spec.Replicas != nil {
		desired = *deployment.Spec.Replicas
	}
	ready, available := deployment.Status.ReadyReplicas, deployment.Status.AvailableReplicas
	state := "running"
	if desired == 0 {
		state = "stopped"
	} else if ready < desired || available < desired {
		state = "progressing"
	}
	return RuntimeState{
		Kind: "kubernetes", Name: deployment.Name, Namespace: deployment.Namespace, State: state,
		Running:  desired > 0 && ready >= desired && available >= desired,
		Replicas: desired, ReadyReplicas: ready, AvailableReplicas: available, UnavailableReplicas: deployment.Status.UnavailableReplicas,
	}
}
