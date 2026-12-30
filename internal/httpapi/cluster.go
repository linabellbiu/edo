package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/dockerengine"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/secret"
)

type clusterHandler struct {
	docker *dockerengine.Service
	kube   *kube.Service
	access *access.Service
	logger *slog.Logger
}

type dockerEndpointRequest struct {
	Name                  string                  `json:"name" binding:"required,max=128"`
	Host                  string                  `json:"host" binding:"required,max=1024"`
	TLS                   *dockerengine.TLSBundle `json:"tls"`
	SSH                   *dockerengine.SSHBundle `json:"ssh"`
	SSHHostKeyFingerprint string                  `json:"ssh_host_key_fingerprint" binding:"max=128"`
}

type runtimeStatusRequest struct {
	Active *bool `json:"active" binding:"required"`
}

type runtimeNameRequest struct {
	Name string `json:"name" binding:"required,max=128"`
}

type dockerEndpointResponse struct {
	ID                    string    `json:"id"`
	Name                  string    `json:"name"`
	HostID                string    `json:"host_id"`
	Host                  string    `json:"host"`
	Local                 bool      `json:"local"`
	TLSConfigured         bool      `json:"tls_configured"`
	SSHConfigured         bool      `json:"ssh_configured"`
	SSHHostKeyFingerprint string    `json:"ssh_host_key_fingerprint,omitempty"`
	IsActive              bool      `json:"is_active"`
	CreatedBy             string    `json:"created_by"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type kubernetesClusterRequest struct {
	Name             string               `json:"name" binding:"required,max=128"`
	Mode             model.KubernetesMode `json:"mode" binding:"required,max=16"`
	DefaultNamespace string               `json:"default_namespace" binding:"max=63"`
	Kubeconfig       *string              `json:"kubeconfig" binding:"omitempty,max=1048576"`
	HostIDs          *[]string            `json:"host_ids" binding:"omitempty,max=500,dive,max=36"`
}

type kubernetesClusterResponse struct {
	ID                   string               `json:"id"`
	Name                 string               `json:"name"`
	Mode                 model.KubernetesMode `json:"mode"`
	APIServer            string               `json:"api_server"`
	DefaultNamespace     string               `json:"default_namespace"`
	KubeconfigConfigured bool                 `json:"kubeconfig_configured"`
	K3d                  bool                 `json:"k3d"`
	IsActive             bool                 `json:"is_active"`
	CreatedBy            string               `json:"created_by"`
	CreatedAt            time.Time            `json:"created_at"`
	UpdatedAt            time.Time            `json:"updated_at"`
	Hosts                []kube.LinkedHost    `json:"hosts"`
}

type kubernetesClusterHostsRequest struct {
	HostIDs *[]string `json:"host_ids" binding:"required,max=500,dive,max=36"`
}

func (h clusterHandler) listDockerEndpoints(c *gin.Context) {
	endpoints, err := h.docker.List(c.Request.Context())
	if err != nil {
		h.logger.Error("查询 Docker 连接列表失败", "operation", "docker_endpoint_list", "request_id", requestIDFrom(c), "err", err)
		writeInternalError(c)
		return
	}
	response := make([]dockerEndpointResponse, 0, len(endpoints))
	for i := range endpoints {
		response = append(response, toDockerEndpointResponse(&endpoints[i]))
	}
	c.JSON(http.StatusOK, gin.H{"endpoints": response})
}

func (h clusterHandler) createDockerEndpoint(c *gin.Context) {
	var request dockerEndpointRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("创建 Docker 连接参数无效", "operation", "docker_endpoint_create_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", dockerengine.ErrInvalidEndpoint.Error())
		return
	}
	actor, _ := currentUser(c)
	endpoint, err := h.docker.Create(c.Request.Context(), actor.ID, toDockerInput(request))
	if err != nil {
		h.writeDockerError(c, "docker_endpoint_create", err)
		return
	}
	setAuditResourceID(c, endpoint.ID)
	c.JSON(http.StatusCreated, gin.H{"endpoint": toDockerEndpointResponse(endpoint)})
}

func (h clusterHandler) testDockerSSH(c *gin.Context) {
	var request dockerEndpointRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("测试 Docker SSH 参数无效", "operation", "docker_ssh_test_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", dockerengine.ErrInvalidSSH.Error())
		return
	}
	result, err := h.docker.TestSSH(c.Request.Context(), toDockerInput(request))
	if err != nil {
		h.logger.Warn("Docker SSH 连接测试失败", "operation", "docker_ssh_test", "request_id", requestIDFrom(c), "err", err)
		switch {
		case errors.Is(err, dockerengine.ErrInvalidSSH):
			writeError(c, http.StatusBadRequest, "invalid_docker_ssh", dockerengine.ErrInvalidSSH.Error())
		case errors.Is(err, dockerengine.ErrSSHDockerDenied):
			writeError(c, http.StatusBadGateway, "docker_ssh_permission_denied", dockerengine.ErrSSHDockerDenied.Error())
		default:
			writeError(c, http.StatusBadGateway, "docker_ssh_unreachable", dockerengine.ErrSSHUnreachable.Error())
		}
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h clusterHandler) updateDockerEndpoint(c *gin.Context) {
	var request dockerEndpointRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("更新 Docker 连接参数无效", "operation", "docker_endpoint_update_bind", "request_id", requestIDFrom(c), "endpoint_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", dockerengine.ErrInvalidEndpoint.Error())
		return
	}
	endpoint, err := h.docker.Update(c.Request.Context(), c.Param("id"), toDockerInput(request))
	if err != nil {
		h.writeDockerError(c, "docker_endpoint_update", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"endpoint": toDockerEndpointResponse(endpoint)})
}

func (h clusterHandler) renameDockerEndpoint(c *gin.Context) {
	var request runtimeNameRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("修改 Docker 连接名称参数无效", "operation", "docker_endpoint_rename_bind", "request_id", requestIDFrom(c), "endpoint_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", dockerengine.ErrInvalidEndpoint.Error())
		return
	}
	endpoint, err := h.docker.Rename(c.Request.Context(), c.Param("id"), request.Name)
	if err != nil {
		h.writeDockerError(c, "docker_endpoint_rename", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"endpoint": toDockerEndpointResponse(endpoint)})
}

func (h clusterHandler) setDockerStatus(c *gin.Context) {
	var request runtimeStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		h.logger.Warn("修改 Docker 连接状态参数无效", "operation", "docker_endpoint_status_bind", "request_id", requestIDFrom(c), "endpoint_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", "Docker 连接状态格式无效")
		return
	}
	if err := h.docker.SetActive(c.Request.Context(), c.Param("id"), *request.Active); err != nil {
		h.writeDockerError(c, "docker_endpoint_status", err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h clusterHandler) pingDocker(c *gin.Context) {
	result, err := h.docker.Ping(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.logger.Error("Docker API 健康检查失败", "operation", "docker_ping", "request_id", requestIDFrom(c), "endpoint_id", c.Param("id"), "err", err)
		if errors.Is(err, dockerengine.ErrEndpointNotFound) {
			writeError(c, http.StatusNotFound, "docker_endpoint_not_found", dockerengine.ErrEndpointNotFound.Error())
		} else {
			writeError(c, http.StatusBadGateway, "docker_unreachable", "无法连接 Docker API，请检查连接配置和网络")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"api_version": result.APIVersion, "os_type": result.OSType, "experimental": result.Experimental})
}

func (h clusterHandler) listContainers(c *gin.Context) {
	all, _ := strconv.ParseBool(c.DefaultQuery("all", "true"))
	result, err := h.docker.ContainerListSnapshot(c.Request.Context(), c.Param("id"), all)
	if err != nil {
		h.logger.Error("查询 Docker 容器失败", "operation", "docker_container_list", "request_id", requestIDFrom(c), "endpoint_id", c.Param("id"), "err", err)
		if errors.Is(err, dockerengine.ErrEndpointNotFound) {
			writeError(c, http.StatusNotFound, "docker_endpoint_not_found", dockerengine.ErrEndpointNotFound.Error())
		} else {
			writeError(c, http.StatusBadGateway, "docker_unreachable", "无法读取 Docker 容器列表")
		}
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func (h clusterHandler) listKubernetesClusters(c *gin.Context) {
	requested, ok := inventoryIDs(c, h.logger, false)
	if !ok {
		return
	}
	clusters, err := h.kube.ListByIDs(c.Request.Context(), requested)
	if err != nil {
		h.logger.Error("查询 Kubernetes 集群列表失败", "operation", "kubernetes_cluster_list", "request_id", requestIDFrom(c), "err", err)
		writeInternalError(c)
		return
	}
	response := make([]kubernetesClusterResponse, 0, len(clusters))
	ids := make([]string, 0, len(clusters))
	for _, cluster := range clusters {
		ids = append(ids, cluster.ID)
	}
	hosts, err := h.clusterHostsForResponse(c, ids)
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_hosts_list", err)
		return
	}
	k3d := map[string]bool{}
	if kinds, err := h.kube.K3dClusterIDs(c.Request.Context(), ids); err != nil {
		h.logger.Warn("读取 k3d 集群标识失败", "operation", "kubernetes_cluster_k3d_list", "request_id", requestIDFrom(c), "err", err)
	} else {
		k3d = kinds
	}
	for i := range clusters {
		item := toKubernetesClusterResponse(&clusters[i], k3d[clusters[i].ID])
		if hosts[clusters[i].ID] != nil {
			item.Hosts = hosts[clusters[i].ID]
		}
		response = append(response, item)
	}
	c.JSON(http.StatusOK, gin.H{"clusters": response})
}

func (h clusterHandler) testKubernetesCluster(c *gin.Context) {
	var request kubernetesClusterRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("测试 Kubernetes 集群参数无效", "operation", "kubernetes_cluster_test_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", kube.ErrInvalidCluster.Error())
		return
	}
	if !h.authorizeKubernetesHostSelection(c, request.HostIDs) {
		return
	}
	result, err := h.kube.Test(c.Request.Context(), toKubernetesInput(request))
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_test_input", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h clusterHandler) createKubernetesCluster(c *gin.Context) {
	var request kubernetesClusterRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("创建 Kubernetes 集群参数无效", "operation", "kubernetes_cluster_create_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", kube.ErrInvalidCluster.Error())
		return
	}
	actor, _ := currentUser(c)
	if !h.authorizeKubernetesHostSelection(c, request.HostIDs) {
		return
	}
	cluster, err := h.kube.Create(c.Request.Context(), actor.ID, toKubernetesInput(request))
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_create", err)
		return
	}
	setAuditResourceID(c, cluster.ID)
	h.respondKubernetesCluster(c, http.StatusCreated, cluster)
}

func (h clusterHandler) authorizeKubernetesHostSelection(c *gin.Context, hostIDs *[]string) bool {
	if hostIDs == nil || len(*hostIDs) == 0 {
		return true
	}
	actor, ok := currentUser(c)
	if !ok || h.access == nil {
		writeError(c, http.StatusForbidden, "permission_denied", "没有修改主机关联的权限")
		return false
	}
	allowed, err := h.access.HasPermission(c.Request.Context(), actor, access.PermissionClusterUpdate)
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_hosts_permission", err)
		return false
	}
	if !allowed {
		writeError(c, http.StatusForbidden, "permission_denied", "没有修改主机关联的权限")
		return false
	}
	return true
}

func (h clusterHandler) updateKubernetesCluster(c *gin.Context) {
	var request kubernetesClusterRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("更新 Kubernetes 集群参数无效", "operation", "kubernetes_cluster_update_bind", "request_id", requestIDFrom(c), "cluster_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", kube.ErrInvalidCluster.Error())
		return
	}
	existing, err := h.kube.Find(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_update_find", err)
		return
	}
	if request.Kubeconfig != nil || request.Mode != existing.Mode {
		actor, ok := currentUser(c)
		allowed := false
		if ok && h.access != nil {
			allowed, err = requestPermission(c, h.access, actor, access.PermissionClusterExecute)
		}
		if err != nil {
			h.writeKubernetesError(c, "kubernetes_cluster_update_connection_permission", err)
			return
		}
		if !allowed {
			h.logger.Warn("修改 Kubernetes 连接缺少执行权限", "operation", "kubernetes_cluster_update_connection_permission", "request_id", requestIDFrom(c), "cluster_id", c.Param("id"))
			writeError(c, http.StatusForbidden, "permission_denied", "没有测试或更换集群连接的权限")
			return
		}
	}
	cluster, err := h.kube.Update(c.Request.Context(), c.Param("id"), toKubernetesInput(request))
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_update", err)
		return
	}
	h.respondKubernetesCluster(c, http.StatusOK, cluster)
}

func (h clusterHandler) setKubernetesHosts(c *gin.Context) {
	var request kubernetesClusterHostsRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_kubernetes_cluster_hosts", kube.ErrInvalidClusterHosts.Error())
		return
	}
	if err := h.kube.SetHosts(c.Request.Context(), c.Param("id"), *request.HostIDs); err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_hosts_update", err)
		return
	}
	cluster, err := h.kube.Find(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_hosts_find", err)
		return
	}
	h.respondKubernetesCluster(c, http.StatusOK, cluster)
}

func (h clusterHandler) clusterHostsForResponse(c *gin.Context, ids []string) (map[string][]kube.LinkedHost, error) {
	actor, ok := currentUser(c)
	if !ok || h.access == nil {
		return map[string][]kube.LinkedHost{}, nil
	}
	for _, permission := range []string{access.PermissionClusterRead, access.PermissionDeploymentRead} {
		allowed, err := h.access.HasPermission(c.Request.Context(), actor, permission)
		if err != nil {
			return nil, err
		}
		if allowed {
			return h.kube.LinkedHosts(c.Request.Context(), ids)
		}
	}
	return map[string][]kube.LinkedHost{}, nil
}

func (h clusterHandler) respondKubernetesCluster(c *gin.Context, status int, cluster *model.KubernetesCluster) {
	hosts, err := h.clusterHostsForResponse(c, []string{cluster.ID})
	if err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_hosts_response", err)
		return
	}
	k3d := false
	if kinds, err := h.kube.K3dClusterIDs(c.Request.Context(), []string{cluster.ID}); err != nil {
		h.logger.Warn("读取 k3d 集群标识失败", "operation", "kubernetes_cluster_k3d", "request_id", requestIDFrom(c), "cluster_id", cluster.ID, "err", err)
	} else {
		k3d = kinds[cluster.ID]
	}
	response := toKubernetesClusterResponse(cluster, k3d)
	if hosts[cluster.ID] != nil {
		response.Hosts = hosts[cluster.ID]
	}
	c.JSON(status, gin.H{"cluster": response})
}

func (h clusterHandler) setKubernetesStatus(c *gin.Context) {
	var request runtimeStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		h.logger.Warn("修改 Kubernetes 集群状态参数无效", "operation", "kubernetes_cluster_status_bind", "request_id", requestIDFrom(c), "cluster_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", "Kubernetes 集群状态格式无效")
		return
	}
	if err := h.kube.SetActive(c.Request.Context(), c.Param("id"), *request.Active); err != nil {
		h.writeKubernetesError(c, "kubernetes_cluster_status", err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h clusterHandler) pingKubernetes(c *gin.Context) {
	version, err := h.kube.Ping(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.logger.Error("Kubernetes API 健康检查失败", "operation", "kubernetes_ping", "request_id", requestIDFrom(c), "cluster_id", c.Param("id"), "err", err)
		if errors.Is(err, kube.ErrClusterNotFound) {
			writeError(c, http.StatusNotFound, "kubernetes_cluster_not_found", kube.ErrClusterNotFound.Error())
		} else {
			writeError(c, http.StatusBadGateway, "kubernetes_unreachable", "无法连接 Kubernetes API，请检查集群凭据和网络")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"version": version})
}

func (h clusterHandler) listNamespaces(c *gin.Context) {
	namespaces, err := h.kube.Namespaces(kubernetesReadContext(c), c.Param("id"))
	if err != nil {
		h.writeKubernetesReadError(c, "kubernetes_namespace_list", err)
		return
	}
	writeKubernetesInventoryHeaders(c)
	c.JSON(http.StatusOK, gin.H{"namespaces": namespaces})
}

func (h clusterHandler) listPods(c *gin.Context) {
	pods, err := h.kube.Pods(kubernetesReadContext(c), c.Param("id"), c.Query("namespace"))
	if err != nil {
		h.writeKubernetesReadError(c, "kubernetes_pod_list", err)
		return
	}
	writeKubernetesInventoryHeaders(c)
	c.JSON(http.StatusOK, gin.H{"pods": pods})
}

func (h clusterHandler) listDeployments(c *gin.Context) {
	deployments, err := h.kube.Deployments(kubernetesReadContext(c), c.Param("id"), c.Query("namespace"))
	if err != nil {
		h.writeKubernetesReadError(c, "kubernetes_deployment_list", err)
		return
	}
	writeKubernetesInventoryHeaders(c)
	c.JSON(http.StatusOK, gin.H{"deployments": deployments})
}

func (h clusterHandler) writeDockerError(c *gin.Context, operation string, err error) {
	h.logger.Warn("Docker 连接操作失败", "operation", operation, "request_id", requestIDFrom(c), "endpoint_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, dockerengine.ErrInvalidEndpoint):
		writeError(c, http.StatusBadRequest, "invalid_docker_endpoint", dockerengine.ErrInvalidEndpoint.Error())
	case errors.Is(err, dockerengine.ErrTLSRequired):
		writeError(c, http.StatusBadRequest, "docker_tls_required", dockerengine.ErrTLSRequired.Error())
	case errors.Is(err, dockerengine.ErrInvalidTLS):
		writeError(c, http.StatusBadRequest, "invalid_docker_tls", dockerengine.ErrInvalidTLS.Error())
	case errors.Is(err, dockerengine.ErrSSHRequired):
		writeError(c, http.StatusBadRequest, "docker_ssh_required", dockerengine.ErrSSHRequired.Error())
	case errors.Is(err, dockerengine.ErrInvalidSSH):
		writeError(c, http.StatusBadRequest, "invalid_docker_ssh", dockerengine.ErrInvalidSSH.Error())
	case errors.Is(err, dockerengine.ErrSSHUnreachable):
		writeError(c, http.StatusBadGateway, "docker_ssh_unreachable", dockerengine.ErrSSHUnreachable.Error())
	case errors.Is(err, dockerengine.ErrSSHDockerDenied):
		writeError(c, http.StatusBadGateway, "docker_ssh_permission_denied", dockerengine.ErrSSHDockerDenied.Error())
	case errors.Is(err, dockerengine.ErrEndpointExists):
		writeError(c, http.StatusConflict, "docker_endpoint_exists", dockerengine.ErrEndpointExists.Error())
	case errors.Is(err, dockerengine.ErrEndpointNotFound):
		writeError(c, http.StatusNotFound, "docker_endpoint_not_found", dockerengine.ErrEndpointNotFound.Error())
	case errors.Is(err, secret.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "secrets_unavailable", secret.ErrUnavailable.Error())
	default:
		writeInternalError(c)
	}
}

func (h clusterHandler) writeKubernetesError(c *gin.Context, operation string, err error) {
	if writeKubernetesAuthorizationError(c, err) {
		return
	}
	h.logger.Warn("Kubernetes 集群操作失败", "operation", operation, "request_id", requestIDFrom(c), "cluster_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, kube.ErrInvalidCluster):
		writeError(c, http.StatusBadRequest, "invalid_kubernetes_cluster", kube.ErrInvalidCluster.Error())
	case errors.Is(err, kube.ErrInvalidClusterHosts):
		writeError(c, http.StatusBadRequest, "invalid_kubernetes_cluster_hosts", kube.ErrInvalidClusterHosts.Error())
	case errors.Is(err, kube.ErrHostClusterOccupied):
		writeError(c, http.StatusConflict, "host_cluster_occupied", kube.ErrHostClusterOccupied.Error())
	case errors.Is(err, kube.ErrClusterHostMismatch):
		writeError(c, http.StatusBadRequest, "kubernetes_cluster_host_mismatch", kube.ErrClusterHostMismatch.Error())
	case errors.Is(err, kube.ErrClusterHostCheckUnavailable):
		writeError(c, http.StatusBadGateway, "kubernetes_cluster_host_check_unavailable", kube.ErrClusterHostCheckUnavailable.Error())
	case errors.Is(err, kube.ErrUnsafeKubeconfig):
		writeError(c, http.StatusBadRequest, "unsafe_kubeconfig", kube.ErrUnsafeKubeconfig.Error())
	case errors.Is(err, kube.ErrKubeconfigRequired):
		writeError(c, http.StatusBadRequest, "kubeconfig_required", kube.ErrKubeconfigRequired.Error())
	case errors.Is(err, kube.ErrClusterUnreachable):
		writeError(c, http.StatusBadGateway, "kubernetes_unreachable", kube.ErrClusterUnreachable.Error())
	case errors.Is(err, kube.ErrClusterExists):
		writeError(c, http.StatusConflict, "kubernetes_cluster_exists", kube.ErrClusterExists.Error())
	case errors.Is(err, kube.ErrCertificateReferenced):
		writeError(c, http.StatusConflict, "kubernetes_cluster_certificate_referenced", kube.ErrCertificateReferenced.Error())
	case errors.Is(err, kube.ErrClusterNotFound):
		writeError(c, http.StatusNotFound, "kubernetes_cluster_not_found", kube.ErrClusterNotFound.Error())
	case errors.Is(err, secret.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "secrets_unavailable", secret.ErrUnavailable.Error())
	default:
		writeInternalError(c)
	}
}

func (h clusterHandler) writeKubernetesReadError(c *gin.Context, operation string, err error) {
	writeKubernetesInventoryHeaders(c)
	if writeKubernetesInventoryPending(c, h.logger, operation, err) {
		return
	}
	if writeKubernetesAuthorizationError(c, err) {
		return
	}
	h.logger.Error("读取 Kubernetes 资源失败", "operation", operation, "request_id", requestIDFrom(c), "cluster_id", c.Param("id"), "namespace", c.Query("namespace"), "err", err)
	if errors.Is(err, kube.ErrClusterNotFound) {
		writeError(c, http.StatusNotFound, "kubernetes_cluster_not_found", kube.ErrClusterNotFound.Error())
	} else if errors.Is(err, kube.ErrInvalidCluster) {
		writeError(c, http.StatusBadRequest, "invalid_namespace", "命名空间格式无效")
	} else {
		writeError(c, http.StatusBadGateway, "kubernetes_unreachable", "无法读取 Kubernetes 资源")
	}
}

func toDockerEndpointResponse(endpoint *model.DockerEndpoint) dockerEndpointResponse {
	return dockerEndpointResponse{
		ID: endpoint.ID, Name: endpoint.Name, HostID: endpoint.HostID, Host: endpoint.Host,
		Local:         dockerengine.IsLocalEndpointID(endpoint.ID),
		TLSConfigured: endpoint.TLSCiphertext != "", SSHConfigured: endpoint.SSHCredentialCiphertext != "",
		SSHHostKeyFingerprint: endpoint.SSHHostKeyFingerprint, IsActive: endpoint.IsActive,
		CreatedBy: endpoint.CreatedBy, CreatedAt: endpoint.CreatedAt, UpdatedAt: endpoint.UpdatedAt,
	}
}

func toDockerInput(request dockerEndpointRequest) dockerengine.Input {
	return dockerengine.Input{
		Name: request.Name, Host: request.Host, TLS: request.TLS, SSH: request.SSH,
		SSHHostKeyFingerprint: request.SSHHostKeyFingerprint,
	}
}

func toKubernetesInput(request kubernetesClusterRequest) kube.Input {
	return kube.Input{
		Name: request.Name, Mode: request.Mode, DefaultNamespace: request.DefaultNamespace, Kubeconfig: request.Kubeconfig, HostIDs: request.HostIDs,
	}
}

func toKubernetesClusterResponse(cluster *model.KubernetesCluster, k3d bool) kubernetesClusterResponse {
	return kubernetesClusterResponse{
		ID: cluster.ID, Name: cluster.Name, Mode: cluster.Mode, APIServer: cluster.APIServer,
		DefaultNamespace: cluster.DefaultNamespace, KubeconfigConfigured: cluster.KubeconfigCiphertext != "", K3d: k3d,
		IsActive: cluster.IsActive, CreatedBy: cluster.CreatedBy,
		CreatedAt: cluster.CreatedAt, UpdatedAt: cluster.UpdatedAt,
	}
}
