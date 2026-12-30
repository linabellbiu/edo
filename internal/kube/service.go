package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"edo/internal/config"
	"edo/internal/model"
	"edo/internal/secret"
)

var (
	ErrInvalidCluster        = errors.New("Kubernetes 集群配置无效")
	ErrClusterExists         = errors.New("Kubernetes 集群名称已存在")
	ErrClusterNotFound       = errors.New("Kubernetes 集群不存在")
	ErrCertificateReferenced = errors.New("集群仍用于证书同步，请先解除关联")
	ErrUnsafeKubeconfig      = errors.New("kubeconfig 包含不允许的外部命令、文件引用或身份模拟配置")
	ErrKubeconfigRequired    = errors.New("请提供 kubeconfig")
	ErrClusterUnreachable    = errors.New("无法连接 Kubernetes API，请检查集群凭据和网络")
)

var clusterNamePattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_. -]{1,127}$`)

type Input struct {
	Name             string
	Mode             model.KubernetesMode
	DefaultNamespace string
	Kubeconfig       *string
	HostIDs          *[]string
}

type ConnectionTest struct {
	APIServer string `json:"api_server"`
	Version   string `json:"version"`
}

type Pod struct {
	UID        string            `json:"uid"`
	Namespace  string            `json:"namespace"`
	Name       string            `json:"name"`
	Phase      string            `json:"phase"`
	NodeName   string            `json:"node_name"`
	PodIP      string            `json:"pod_ip"`
	Labels     map[string]string `json:"labels"`
	CreatedAt  time.Time         `json:"created_at"`
	Containers []string          `json:"containers"`
}

type Deployment struct {
	Namespace          string            `json:"namespace"`
	Name               string            `json:"name"`
	Replicas           int32             `json:"replicas"`
	ReadyReplicas      int32             `json:"ready_replicas"`
	AvailableReplicas  int32             `json:"available_replicas"`
	UpdatedReplicas    int32             `json:"updated_replicas"`
	Generation         int64             `json:"generation"`
	ObservedGeneration int64             `json:"observed_generation"`
	Labels             map[string]string `json:"labels"`
}

type Service struct {
	realtime interface {
		Changed(context.Context, string, string)
	}
	db                    *gorm.DB
	secrets               *secret.Manager
	config                config.Runtime
	nodeMonitor           *nodeMonitor
	topologyHosts         *topologyHostIdentityCache
	queries               *resourceQueryCache
	connections           *connectionStatusCache
	inventory             *resourceInventory
	hostIdentityProbe     hostIdentityReader
	authorizationResolver func(context.Context, *model.KubernetesCluster, bool) (*clusterAuthorization, error)
	queryTransaction      bool
}

func (s *Service) ConfigureRealtime(bus interface {
	Changed(context.Context, string, string)
}) {
	s.realtime = bus
}

func (s *Service) notifyRBAC(ctx context.Context, clusterID string) {
	if s.realtime != nil {
		s.realtime.Changed(ctx, "cluster_rbac", clusterID)
	}
}

// WithTransaction 让集群连接校验与上层聚合资源共享同一个数据库事务。
// 返回浅拷贝，避免修改并发请求正在使用的 Service。
func (s *Service) WithTransaction(tx *gorm.DB) *Service {
	if s == nil || tx == nil {
		return s
	}
	clone := *s
	clone.db = tx
	// Transaction-bound transports cannot enter the process-wide client cache.
	clone.queries = nil
	clone.queryTransaction = true
	return &clone
}

func NewService(db *gorm.DB, secrets *secret.Manager, cfg config.Runtime) *Service {
	return &Service{db: db, secrets: secrets, config: cfg, queries: newResourceQueryCache(), connections: newConnectionStatusCache(), topologyHosts: newTopologyHostIdentityCache()}
}

func (s *Service) List(ctx context.Context) ([]model.KubernetesCluster, error) {
	return s.ListByIDs(ctx, nil)
}

func (s *Service) ListByIDs(ctx context.Context, ids []string) ([]model.KubernetesCluster, error) {
	var clusters []model.KubernetesCluster
	query := s.db.WithContext(ctx).Order("name ASC")
	if ids != nil {
		query = query.Where("uuid IN ?", ids)
	}
	if err := query.Find(&clusters).Error; err != nil {
		return nil, fmt.Errorf("查询 Kubernetes 集群失败: %w", err)
	}
	return clusters, nil
}

// K3dClusterIDs 返回通过 EDO k3d 安装创建的集群，供界面提示容器集群的宿主机端口发布方式。
func (s *Service) K3dClusterIDs(ctx context.Context, ids []string) (map[string]bool, error) {
	result := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var records []model.K3sInstallation
	if err := s.db.WithContext(ctx).Select("cluster_id", "preview").Where("cluster_id IN ? AND action = ? AND status = ?", ids, "create", "succeeded").Find(&records).Error; err != nil {
		return nil, fmt.Errorf("查询 k3d 安装记录失败: %w", err)
	}
	for _, record := range records {
		var preview struct {
			Mode  string `json:"mode"`
			Hosts []struct {
				ID string `json:"id"`
			} `json:"hosts"`
		}
		// 本地 k3d 集群运行在 EDO 的隔离 Docker 内，不向宿主机发布端口，不在此标记为可发布集群。
		if json.Unmarshal(record.Preview, &preview) == nil && preview.Mode == "k3d" && len(preview.Hosts) > 0 && preview.Hosts[0].ID != "" && preview.Hosts[0].ID != model.BuiltinLocalHostID {
			result[record.ClusterID] = true
		}
	}
	return result, nil
}

func (s *Service) Find(ctx context.Context, id string) (*model.KubernetesCluster, error) {
	var cluster model.KubernetesCluster
	if err := s.db.WithContext(ctx).First(&cluster, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrClusterNotFound
		}
		return nil, fmt.Errorf("查询 Kubernetes 集群失败: %w", err)
	}
	return &cluster, nil
}

func (s *Service) Create(ctx context.Context, actorID string, input Input) (*model.KubernetesCluster, error) {
	ctx, cancel := s.hostValidationContext(ctx)
	defer cancel()
	id := uuid.NewString()
	name, namespace, apiServer, encrypted, err := s.normalize(id, nil, input)
	if err != nil {
		return nil, err
	}
	connectionInput := input
	connectionInput.HostIDs = nil
	if _, err := s.Test(ctx, connectionInput); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	cluster := &model.KubernetesCluster{
		ID: id, Name: name, Mode: input.Mode, APIServer: apiServer,
		DefaultNamespace: namespace, KubeconfigCiphertext: encrypted,
		IsActive: true, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	cluster.DepartmentID, cluster.ProjectID = clusterScope(ctx)
	var verified []model.Host
	if input.HostIDs != nil {
		verified, err = s.validateHostSelection(ctx, cluster, *input.HostIDs, nil)
		if err != nil {
			return nil, err
		}
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(cluster).Error; err != nil {
			return err
		}
		if input.HostIDs != nil {
			return replaceClusterHosts(tx, cluster, *input.HostIDs, verified)
		}
		return nil
	}); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrClusterExists
		}
		return nil, fmt.Errorf("创建 Kubernetes 集群失败: %w", err)
	}
	if s.realtime != nil {
		s.realtime.Changed(ctx, "cluster_list", cluster.DepartmentID)
	}
	return cluster, nil
}

// Test 使用尚未保存的连接配置访问 Kubernetes API，不写入 kubeconfig 或集群记录。
func (s *Service) Test(ctx context.Context, input Input) (*ConnectionTest, error) {
	ctx, cancelAll := s.hostValidationContext(ctx)
	defer cancelAll()
	name := strings.TrimSpace(input.Name)
	if !clusterNamePattern.MatchString(name) || utf8.RuneCountInString(name) > 128 {
		return nil, ErrInvalidCluster
	}
	if _, err := normalizeNamespace(input.DefaultNamespace); err != nil {
		return nil, err
	}
	restConfig, err := restConfigFromInput(input)
	if err != nil {
		return nil, err
	}
	s.configureRESTConfig(restConfig)

	requestContext := ctx
	cancel := func() {}
	if s.config.ConnectTimeout > 0 {
		requestContext, cancel = context.WithTimeout(ctx, s.config.ConnectTimeout)
	}
	defer cancel()

	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("%w: 初始化 Kubernetes 客户端失败: %w", ErrClusterUnreachable, err)
	}
	body, err := clientset.Discovery().RESTClient().Get().AbsPath("/version").Do(requestContext).Raw()
	if err != nil {
		return nil, fmt.Errorf("%w: 请求 Kubernetes API %q 失败: %w", ErrClusterUnreachable, restConfig.Host, err)
	}
	var info version.Info
	if err := json.Unmarshal(body, &info); err != nil || strings.TrimSpace(info.GitVersion) == "" {
		if err == nil {
			err = errors.New("版本字段为空")
		}
		return nil, fmt.Errorf("%w: 解析 Kubernetes API 版本失败: %w", ErrClusterUnreachable, err)
	}
	if input.HostIDs != nil && len(*input.HostIDs) > 0 {
		departmentID, projectID := clusterScope(ctx)
		candidate := &model.KubernetesCluster{Mode: input.Mode, APIServer: restConfig.Host, DepartmentID: departmentID, ProjectID: projectID, IsActive: true}
		if _, err := s.validateHostSelection(ctx, candidate, *input.HostIDs, restConfig); err != nil {
			return nil, err
		}
	}
	return &ConnectionTest{APIServer: restConfig.Host, Version: info.GitVersion}, nil
}

func (s *Service) Update(ctx context.Context, id string, input Input) (*model.KubernetesCluster, error) {
	ctx, cancel := s.hostValidationContext(ctx)
	defer cancel()
	existing, err := s.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	name, namespace, apiServer, encrypted, err := s.normalize(id, existing, input)
	if err != nil {
		return nil, err
	}
	candidate := *existing
	renamed := existing.Name != name
	candidate.Name, candidate.DefaultNamespace, candidate.Mode = name, namespace, input.Mode
	candidate.APIServer, candidate.KubeconfigCiphertext = apiServer, encrypted
	connectionChanged := candidate.Mode != existing.Mode || candidate.APIServer != existing.APIServer || candidate.KubeconfigCiphertext != existing.KubeconfigCiphertext
	if connectionChanged {
		if err := s.RequireRBACManagementForConnectionChange(ctx, existing); err != nil {
			return nil, err
		}
	}
	if input.Kubeconfig != nil || input.Mode != existing.Mode {
		// 保存时复用真实连接测试；主机身份仍由下方统一核验，避免重复探测。
		connectionInput := input
		connectionInput.HostIDs = nil
		if _, err := s.Test(ctx, connectionInput); err != nil {
			return nil, err
		}
	}
	var verified []model.Host
	var hostIDs []string
	checkExistingLinks := input.HostIDs == nil && input.Kubeconfig != nil
	if input.HostIDs != nil {
		hostIDs = *input.HostIDs
	} else if checkExistingLinks {
		hostIDs, err = clusterLinkedHostIDs(s.db.WithContext(ctx), existing.ID)
		if err != nil {
			return nil, err
		}
	}
	if input.HostIDs != nil || checkExistingLinks {
		verified, err = s.validateHostSelection(ctx, &candidate, hostIDs, nil)
		if err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	var policyChanged bool
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.KubernetesCluster
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "uuid = ?", existing.ID).Error; err != nil {
			return err
		}
		if !sameClusterConnection(*existing, current) {
			return ErrClusterHostCheckUnavailable
		}
		if connectionChanged {
			if err := CheckCertificateReference(tx, existing.ID); err != nil {
				return err
			}
		}
		if checkExistingLinks {
			currentIDs, err := clusterLinkedHostIDs(tx, existing.ID)
			if err != nil {
				return err
			}
			if !slices.Equal(currentIDs, hostIDs) {
				return ErrClusterHostCheckUnavailable
			}
			if err := verifyHostSnapshots(tx, verified); err != nil {
				return err
			}
		}
		if err := tx.Model(existing).Updates(map[string]any{
			"name": name, "mode": input.Mode, "api_server": apiServer,
			"default_namespace": namespace, "kubeconfig_ciphertext": encrypted, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		if connectionChanged {
			changed, err := s.WithTransaction(tx).markRBACConnectionChanged(ctx, existing.ID)
			if err != nil {
				return err
			}
			policyChanged = changed
		}
		if input.HostIDs != nil {
			return replaceClusterHosts(tx, existing, *input.HostIDs, verified)
		}
		return nil
	}); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrClusterExists
		}
		return nil, fmt.Errorf("更新 Kubernetes 集群失败: %w", err)
	}
	existing.Name, existing.Mode, existing.APIServer = name, input.Mode, apiServer
	existing.DefaultNamespace, existing.KubeconfigCiphertext, existing.UpdatedAt = namespace, encrypted, now
	s.invalidateClusterQueries(id)
	if s.realtime != nil {
		if renamed {
			s.realtime.Changed(ctx, "cluster_list", existing.DepartmentID)
		} else {
			s.realtime.Changed(ctx, "clusters", id)
		}
	}
	if policyChanged {
		s.notifyRBAC(ctx, id)
	}
	return existing, nil
}

// CheckCertificateReference 在授权后的连接变更与卸载流程复用。等待重试的目标也需要保留原集群身份。
func CheckCertificateReference(db *gorm.DB, clusterID string) error {
	var target model.CertificateTarget
	if err := db.Select("uuid").Where("cluster_id = ? AND kind = ?", clusterID, "kubernetes").Limit(1).Find(&target).Error; err != nil {
		slog.ErrorContext(db.Statement.Context, "核对集群证书同步引用失败", "cluster_id", clusterID, "err", err)
		return err
	}
	if target.ID != "" {
		slog.WarnContext(db.Statement.Context, "集群仍用于证书同步", "cluster_id", clusterID, "target_id", target.ID, "err", ErrCertificateReferenced)
		return ErrCertificateReferenced
	}
	return nil
}

func (s *Service) SetActive(ctx context.Context, id string, active bool) error {
	cluster, err := s.Find(ctx, id)
	if err != nil {
		return err
	}
	if err := s.RequireRBACManagementForConnectionChange(ctx, cluster); err != nil {
		return err
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.KubernetesCluster{}).Where("uuid = ?", id).
			Updates(map[string]any{"is_active": active, "updated_at": time.Now().UTC()})
		if result.Error != nil {
			return fmt.Errorf("修改 Kubernetes 集群状态失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrClusterNotFound
		}
		// 更新已锁定集群行，与新增同步目标串行。存在引用时回滚停用。
		if !active {
			return CheckCertificateReference(tx, id)
		}
		return nil
	}); err != nil {
		return err
	}
	s.invalidateClusterQueries(id)
	if s.realtime != nil && cluster.IsActive != active {
		s.realtime.Changed(ctx, "clusters", id)
	}
	return nil
}

func (s *Service) Ping(ctx context.Context, id string) (string, error) {
	// 主动测试始终现场核验，后台主机巡检单独读取快照。
	connection, err := s.clusterQueries(ctx, id)
	if err != nil {
		return "", err
	}
	body, err := connection.typed.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Raw()
	if err != nil {
		return "", fmt.Errorf("Kubernetes API 健康检查失败: %w", err)
	}
	var info version.Info
	if err := json.Unmarshal(body, &info); err != nil {
		return "", fmt.Errorf("解析 Kubernetes API 版本失败: %w", err)
	}
	s.recordConnectionSuccess(connection, info.GitVersion)
	return info.GitVersion, nil
}

func (s *Service) Namespaces(ctx context.Context, id string) ([]string, error) {
	requestContext, cancel := context.WithTimeout(ctx, s.config.RequestTimeout)
	defer cancel()
	def, _ := ResourceType("namespaces")
	names := []string{}
	continuation := ""
	for range 20 {
		result, err := s.listObservedResources(requestContext, id, def, "", metav1.ListOptions{Limit: 500, Continue: continuation})
		if err != nil {
			return nil, fmt.Errorf("查询 Kubernetes 命名空间失败: %w", err)
		}
		for _, item := range result.Items {
			names = append(names, item.GetName())
		}
		continuation = result.GetContinue()
		if continuation == "" {
			return names, nil
		}
	}
	return nil, fmt.Errorf("Kubernetes 命名空间超过数量上限")
}

func (s *Service) Pods(ctx context.Context, id, namespace string) ([]Pod, error) {
	namespace, err := normalizeNamespace(namespace)
	if err != nil {
		return nil, err
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, id, "pods", namespace, "read", false)
	if err != nil {
		return nil, err
	}
	requestContext, cancel := context.WithTimeout(ctx, s.config.RequestTimeout)
	defer cancel()
	options := metav1.ListOptions{Limit: 500}
	var items []corev1.Pod
	if s.inventoryRead(requestContext) {
		def, _ := ResourceType("pods")
		items, _, err = inventoryTypedList[corev1.Pod](requestContext, s, query, def, namespace, options)
	} else {
		var result *corev1.PodList
		result, err = query.typed.CoreV1().Pods(namespace).List(requestContext, options)
		if result != nil {
			items = result.Items
		}
	}
	if err != nil {
		return nil, fmt.Errorf("查询 Kubernetes Pod 失败: %w", err)
	}
	pods := make([]Pod, 0, len(items))
	for _, item := range items {
		containers := make([]string, 0, len(item.Spec.Containers))
		for _, container := range item.Spec.Containers {
			containers = append(containers, container.Name)
		}
		pods = append(pods, Pod{
			UID: string(item.UID), Namespace: item.Namespace, Name: item.Name, Phase: string(item.Status.Phase),
			NodeName: item.Spec.NodeName, PodIP: item.Status.PodIP, Labels: item.Labels,
			CreatedAt: item.CreationTimestamp.Time, Containers: containers,
		})
	}
	return pods, nil
}

func (s *Service) Deployments(ctx context.Context, id, namespace string) ([]Deployment, error) {
	namespace, err := normalizeNamespace(namespace)
	if err != nil {
		return nil, err
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, id, "deployments", namespace, "read", false)
	if err != nil {
		return nil, err
	}
	requestContext, cancel := context.WithTimeout(ctx, s.config.RequestTimeout)
	defer cancel()
	options := metav1.ListOptions{Limit: 500}
	var items []appsv1.Deployment
	if s.inventoryRead(requestContext) {
		def, _ := ResourceType("deployments")
		items, _, err = inventoryTypedList[appsv1.Deployment](requestContext, s, query, def, namespace, options)
	} else {
		var result *appsv1.DeploymentList
		result, err = query.typed.AppsV1().Deployments(namespace).List(requestContext, options)
		if result != nil {
			items = result.Items
		}
	}
	if err != nil {
		return nil, fmt.Errorf("查询 Kubernetes Deployment 失败: %w", err)
	}
	deployments := make([]Deployment, 0, len(items))
	for _, item := range items {
		replicas := int32(0)
		if item.Spec.Replicas != nil {
			replicas = *item.Spec.Replicas
		}
		deployments = append(deployments, Deployment{
			Namespace: item.Namespace, Name: item.Name, Replicas: replicas,
			ReadyReplicas: item.Status.ReadyReplicas, AvailableReplicas: item.Status.AvailableReplicas,
			UpdatedReplicas: item.Status.UpdatedReplicas, Generation: item.Generation,
			ObservedGeneration: item.Status.ObservedGeneration, Labels: item.Labels,
		})
	}
	return deployments, nil
}

func (s *Service) Clientset(ctx context.Context, id string) (*kubernetes.Clientset, error) {
	connection, err := s.clusterQueries(ctx, id)
	if err != nil {
		return nil, err
	}
	return connection.typed, nil
}

func (s *Service) RESTConfig(ctx context.Context, id string) (*rest.Config, error) {
	connection, err := s.clusterQueries(ctx, id)
	if err != nil {
		return nil, err
	}
	// Callers such as PodLogs customize timeouts. Never share a mutable config.
	return rest.CopyConfig(connection.config), nil
}

func (s *Service) restConfigForCluster(cluster *model.KubernetesCluster) (*rest.Config, error) {
	var result *rest.Config
	var err error
	switch cluster.Mode {
	case model.KubernetesKubeconfig:
		var raw string
		raw, err = s.secrets.Decrypt(cluster.KubeconfigCiphertext, kubeconfigAAD(cluster.ID))
		if err == nil {
			result, err = safeRESTConfig([]byte(raw))
		}
	default:
		err = ErrInvalidCluster
	}
	if err != nil {
		return nil, fmt.Errorf("加载 Kubernetes 连接配置失败: %w", err)
	}
	s.configureRESTConfig(result)
	return result, nil
}

func (s *Service) configureRESTConfig(result *rest.Config) {
	result.Timeout = s.config.RequestTimeout
	result.QPS = 20
	result.Burst = 40
	result.UserAgent = "edo"
}

func (s *Service) normalize(
	id string,
	existing *model.KubernetesCluster,
	input Input,
) (name, namespace, apiServer, encrypted string, err error) {
	name = strings.TrimSpace(input.Name)
	if !clusterNamePattern.MatchString(name) || utf8.RuneCountInString(name) > 128 {
		err = ErrInvalidCluster
		return
	}
	namespace, err = normalizeNamespace(input.DefaultNamespace)
	if err != nil {
		return
	}
	if existing != nil {
		encrypted = existing.KubeconfigCiphertext
		apiServer = existing.APIServer
	}
	switch input.Mode {
	case model.KubernetesKubeconfig:
		if input.Kubeconfig != nil {
			value := strings.TrimSpace(*input.Kubeconfig)
			if value == "" || len(value) > 1024*1024 {
				err = ErrKubeconfigRequired
				return
			}
			var restConfig *rest.Config
			restConfig, err = safeRESTConfig([]byte(value))
			if err != nil {
				return
			}
			apiServer = restConfig.Host
			encrypted, err = s.secrets.Encrypt(value, kubeconfigAAD(id))
			if err != nil {
				err = fmt.Errorf("加密 kubeconfig 失败: %w", err)
				return
			}
		} else if existing == nil || existing.Mode != model.KubernetesKubeconfig || encrypted == "" {
			err = ErrKubeconfigRequired
			return
		}
	default:
		err = ErrInvalidCluster
	}
	return
}

func safeRESTConfig(data []byte) (*rest.Config, error) {
	rawConfig, err := clientcmd.Load(data)
	if err != nil {
		return nil, ErrInvalidCluster
	}
	for _, cluster := range rawConfig.Clusters {
		if cluster == nil || cluster.CertificateAuthority != "" || cluster.ProxyURL != "" || cluster.InsecureSkipTLSVerify {
			return nil, ErrUnsafeKubeconfig
		}
		parsed, err := url.Parse(cluster.Server)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, ErrInvalidCluster
		}
	}
	for _, authInfo := range rawConfig.AuthInfos {
		if authInfo == nil || authInfo.Exec != nil || authInfo.AuthProvider != nil ||
			authInfo.ClientCertificate != "" || authInfo.ClientKey != "" || authInfo.TokenFile != "" ||
			authInfo.Impersonate != "" || len(authInfo.ImpersonateGroups) > 0 || len(authInfo.ImpersonateUserExtra) > 0 {
			return nil, ErrUnsafeKubeconfig
		}
	}
	// 使用已校验的配置构造连接，避免官方字节入口再次解析同一份 kubeconfig。
	result, err := clientcmd.NewNonInteractiveClientConfig(*rawConfig, "", &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, ErrInvalidCluster
	}
	return result, nil
}

func restConfigFromInput(input Input) (*rest.Config, error) {
	switch input.Mode {
	case model.KubernetesKubeconfig:
		if input.Kubeconfig == nil {
			return nil, ErrKubeconfigRequired
		}
		value := strings.TrimSpace(*input.Kubeconfig)
		if value == "" || len(value) > 1024*1024 {
			return nil, ErrKubeconfigRequired
		}
		return safeRESTConfig([]byte(value))
	default:
		return nil, ErrInvalidCluster
	}
}

func normalizeNamespace(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "default"
	}
	if messages := validation.IsDNS1123Label(value); len(messages) > 0 {
		return "", ErrInvalidCluster
	}
	return value, nil
}

func kubeconfigAAD(id string) []byte { return []byte("kubernetes_cluster:" + id + ":kubeconfig") }
