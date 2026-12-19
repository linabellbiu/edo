//go:build k3d_integration

package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func openRBACLiveStreams(t *testing.T, router http.Handler, user *http.Cookie, projectID, clusterID, namespace, podUID string) func() {
	t.Helper()
	if podUID == "" {
		t.Fatal("缺少验收 Pod UID")
	}
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	host := "ws" + strings.TrimPrefix(server.URL, "http")
	target := url.PathEscape(clusterID) + "/namespaces/" + url.PathEscape(namespace) + "/pods/demo/containers/demo"
	header := http.Header{"Cookie": {user.Name + "=" + user.Value}, "X-EDO-Project-ID": {projectID}}
	open := func(path, protocol string) *websocket.Conn {
		t.Helper()
		dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second, Subprotocols: []string{protocol}}
		conn, response, err := dialer.DialContext(t.Context(), host+path+"&pod_uid="+url.QueryEscape(podUID), header)
		if err != nil {
			if response != nil {
				response.Body.Close()
			}
			t.Fatalf("%s 握手失败：%v", protocol, err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if conn.Subprotocol() != protocol {
			t.Fatalf("%s 未协商预期的子协议", protocol)
		}
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
		ready := false
		var output bytes.Buffer
		for {
			kind, data, err := conn.ReadMessage()
			if err != nil {
				t.Fatalf("%s 未收到有效输出：%v", protocol, err)
			}
			if kind == websocket.TextMessage {
				var event terminalEvent
				if json.Unmarshal(data, &event) != nil || event.Type != "ready" || ready {
					t.Fatalf("%s 启动时收到意外事件 %q", protocol, event.Type)
				}
				ready = true
				if protocol == terminalSubprotocol {
					// 两段拼接后的标记不会出现在终端的输入回显里。
					_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
					if err := conn.WriteMessage(websocket.BinaryMessage, []byte("printf '%s%s\\n' 'edo_exec_' 'verified'\r")); err != nil {
						t.Fatalf("发送终端探测命令失败：%v", err)
					}
				}
			} else if kind == websocket.BinaryMessage {
				output.Write(data)
			}
			if ready && ((protocol == containerLogSubprotocol && bytes.Contains(output.Bytes(), []byte("edo-rbac-test "+namespace+" demo"))) ||
				(protocol == terminalSubprotocol && bytes.Contains(output.Bytes(), []byte("edo_exec_verified")))) {
				return conn
			}
		}
	}
	logs := open("/api/v1/kubernetes/clusters/"+target+"/logs/ws?tail=1&follow=true&timestamps=false", containerLogSubprotocol)
	exec := open("/api/v1/terminals/kubernetes/"+target+"/ws?shell=sh&columns=100&rows=30", terminalSubprotocol)
	return func() {
		t.Helper()
		// 两条流共享同一个时间窗，不能把读超时当成服务端撤权断开。
		deadline := time.Now().Add(15 * time.Second)
		for name, conn := range map[string]*websocket.Conn{"日志": logs, "终端": exec} {
			_ = conn.SetReadDeadline(deadline)
			ended := false
			for {
				kind, data, err := conn.ReadMessage()
				if err != nil {
					closed, ok := errors.AsType[*websocket.CloseError](err)
					if !ok || (closed.Code != websocket.ClosePolicyViolation &&
						closed.Code != websocket.CloseNormalClosure && !ended) {
						t.Errorf("撤权后 %s 未按期关闭：%v", name, err)
					} else {
						t.Logf("%s 连接已关闭，WebSocket 状态码 %d", name, closed.Code)
					}
					break
				}
				if kind == websocket.TextMessage {
					var event terminalEvent
					if json.Unmarshal(data, &event) == nil && (event.Type == "exit" || event.Type == "complete" || event.Type == "error") {
						ended = true
					}
				}
			}
		}
	}
}
