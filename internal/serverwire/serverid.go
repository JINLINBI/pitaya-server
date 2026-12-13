package serverwire

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
)

// ResolveServerID 解析稳定的 Pitaya server.ID（运维可观测 / 排障）。
// 优先级：PITAYA_SERVER_ID > PITAYA_SERVER_SERIAL > --node_id 推导（{svType}-{nodeID}）。
// 都未提供时返回空串，由 Pitaya Builder 默认 UUID 填充。
func ResolveServerID(svType string, nodeID int) (string, error) {
	if v := strings.TrimSpace(os.Getenv("PITAYA_SERVER_ID")); v != "" {
		if err := validateServerID(v); err != nil {
			return "", fmt.Errorf("PITAYA_SERVER_ID: %w", err)
		}
		return v, nil
	}
	if v := strings.TrimSpace(os.Getenv("PITAYA_SERVER_SERIAL")); v != "" {
		if err := validateServerID(v); err != nil {
			return "", fmt.Errorf("PITAYA_SERVER_SERIAL: %w", err)
		}
		return v, nil
	}
	if nodeID > 0 {
		typ := strings.TrimSpace(svType)
		if typ == "" {
			typ = "node"
		}
		id := fmt.Sprintf("%s-%d", typ, nodeID)
		if err := validateServerID(id); err != nil {
			return "", err
		}
		return id, nil
	}
	return "", nil
}

func validateServerID(id string) error {
	if id == "" {
		return fmt.Errorf("must not be empty")
	}
	if strings.ContainsAny(id, " \t\n\r") {
		return fmt.Errorf("%q must not contain whitespace", id)
	}
	if strings.Contains(id, "/") {
		return fmt.Errorf("%q must not contain '/'", id)
	}
	return nil
}

// RequireStableServerID 集群多副本场景建议设稳定 ID；开启后未解析到 ID 则失败。
func RequireStableServerID() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PITAYA_REQUIRE_STABLE_SERVER_ID")))
	switch v {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// ApplyServerID 在 Build 前写入 builder.Server.ID（SD/RPC 持有同一指针）。
// id 为空且 RequireStableServerID 时返回错误；否则保留 Builder 默认 UUID。
func ApplyServerID(builder *pitaya.Builder, id string) error {
	if builder == nil || builder.Server == nil {
		return fmt.Errorf("builder/server is nil")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		if RequireStableServerID() {
			return fmt.Errorf("PITAYA_REQUIRE_STABLE_SERVER_ID=1 but no PITAYA_SERVER_ID / PITAYA_SERVER_SERIAL / --node_id")
		}
		return nil
	}
	if err := validateServerID(id); err != nil {
		return err
	}
	builder.Server.ID = id
	return nil
}

// AnnotateServerMetadata 写入运维元数据（node_id 等），便于 etcd SD 排查。
func AnnotateServerMetadata(server *cluster.Server, nodeID int) {
	if server == nil {
		return
	}
	if server.Metadata == nil {
		server.Metadata = map[string]string{}
	}
	if nodeID > 0 {
		server.Metadata["node_id"] = strconv.Itoa(nodeID)
	}
}
