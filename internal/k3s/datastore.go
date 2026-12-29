package k3s

import (
	"context"
	"log/slog"
	"strings"
)

func validateDatastoreSelection(input Input) error {
	if input.Datastore == "" {
		return nil
	}
	if input.Action != "create" || input.Mode != "native" {
		return &ValidationError{Message: "数据库类型仅可在新建原生 K3s 集群时选择"}
	}
	if input.Datastore != "sqlite" && input.Datastore != "etcd" {
		return &ValidationError{Message: "请选择 SQLite 或内嵌 etcd"}
	}
	return nil
}

// 预览使用合并后的选项，执行时复核保存的快照。连接串可能包含凭据。
func validateDatastoreEndpoint(ctx context.Context, input Input) error {
	endpoint, _ := input.ServerOptions["datastore-endpoint"].(string)
	scheme, _, _ := strings.Cut(strings.TrimSpace(endpoint), ":")
	switch strings.ToLower(scheme) {
	case "mysql", "mariadb":
		err := &ValidationError{Message: "不支持该外部数据库，请更换 K3s 数据存储"}
		slog.WarnContext(ctx, "K3s 外部数据库类型不受支持", "operation", "k3s_validate_datastore", "err", err)
		return err
	}
	return nil
}

func applyDatastore(ctx context.Context, input *Input) error {
	if err := validateDatastoreEndpoint(ctx, *input); err != nil {
		return err
	}
	// 未指定类型的调用沿用原有自定义配置，保留外部数据库能力。
	if input.Datastore == "" {
		return nil
	}
	if endpoint, _ := input.ServerOptions["datastore-endpoint"].(string); endpoint != "" {
		return &ValidationError{Message: "已配置自定义数据库连接，请先清除该连接再选择 SQLite 或内嵌 etcd"}
	}
	etcd := input.Datastore == "etcd"
	if value, exists := input.ServerOptions["cluster-init"]; exists && value != etcd {
		return &ValidationError{Message: "高级配置的内嵌 etcd 初始化选项与数据库类型冲突，请调整后重新检测"}
	}
	if input.ServerOptions == nil {
		input.ServerOptions = map[string]any{}
	}
	if etcd {
		input.ServerOptions["cluster-init"] = true
	} else {
		delete(input.ServerOptions, "cluster-init")
	}
	return nil
}
