package webui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"airshutter/pkg/canon"
	"airshutter/pkg/ptpip"
)

//go:embed static/index.html
var staticFS embed.FS

type apiRequest struct {
	IP   string `json:"ip"`
	Port int    `json:"port,omitempty"`
}

type apiResponse struct {
	Model         string `json:"model,omitempty"`
	Firmware      string `json:"firmware,omitempty"`
	MaskedSerial  string `json:"maskedSerial,omitempty"`
	HasShutter    bool   `json:"hasShutter"`
	ShutterCount  uint32 `json:"shutterCount"`
	HasMirror     bool   `json:"hasMirror"`
	MirrorCount   uint32 `json:"mirrorCount"`
	Timestamp     string `json:"timestamp,omitempty"`
	DiagnosticLog string `json:"diagnosticLog,omitempty"`
	Error         string `json:"error,omitempty"`
}

// Serve starts the local Web UI server and opens the user's browser.
func Serve(listenAddr string) error {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/discover", handleDiscover)
	mux.HandleFunc("/api/probe", handleCamera(false))
	mux.HandleFunc("/api/read", handleCamera(true))

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		// Fall back to an ephemeral localhost port if the default port is busy.
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
	}

	url := fmt.Sprintf("http://%s", ln.Addr().String())
	fmt.Printf("AirShutter Web UI 已启动: %s\n", url)
	fmt.Println("提示: 保持此窗口开启，在浏览器中操作即可；按 Ctrl+C 退出。")
	go openBrowser(url)

	return http.Serve(ln, mux)
}

func handleDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	endpoints, err := (ptpip.MDNSDiscoverer{}).Discover(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cameras": endpoints})
}

func handleCamera(readShutter bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Error: "method not allowed"})
			return
		}

		var req apiRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Error: "请求格式错误"})
			return
		}
		ip := strings.TrimSpace(req.IP)
		if ip == "" {
			writeJSON(w, http.StatusBadRequest, apiResponse{Error: "请填写相机 IP 地址"})
			return
		}
		port := req.Port
		if port == 0 {
			port = ptpip.DefaultPort
		}

		client := ptpip.NewClient(ptpip.Config{
			IP:           ip,
			Port:         port,
			FriendlyName: "AirShutter",
			Timeout:      15 * time.Second,
		})

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		if err := client.Connect(ctx); err != nil {
			writeJSON(w, http.StatusBadGateway, apiResponse{Error: fmt.Sprintf("连接相机失败: %v", err)})
			return
		}
		defer client.Close()

		if err := client.OpenSession(1); err != nil {
			writeJSON(w, http.StatusBadGateway, apiResponse{Error: fmt.Sprintf("OpenSession 失败: %v", err)})
			return
		}
		defer func() {
			_ = client.CloseSession()
		}()

		info, err := client.GetDeviceInfo()
		if err != nil {
			writeJSON(w, http.StatusBadGateway, apiResponse{Error: fmt.Sprintf("GetDeviceInfo 失败: %v", err)})
			return
		}

		res := apiResponse{
			Model:         info.Model,
			Firmware:      info.DeviceVersion,
			MaskedSerial:  canon.MaskSerialNumber(info.SerialNumber),
			Timestamp:     time.Now().Format("2006-01-02 15:04:05"),
			DiagnosticLog: canon.FormatDiagnosticReport(info, client.CameraHandshakeInfo()),
		}

		if readShutter {
			if !info.SupportsOperation(canon.OpCanonFactorySend) || !info.SupportsOperation(canon.OpCanonFactoryRecv) {
				writeJSON(w, http.StatusUnprocessableEntity, apiResponse{
					Error:         fmt.Sprintf("设备 %s 不支持 0x9052/0x9053 只读工厂通道", info.Model),
					DiagnosticLog: res.DiagnosticLog,
				})
				return
			}
			if info.SupportsOperation(0x9114) {
				_, _, _ = client.SendOperation(0x9114, nil, 1)
			}
			if info.SupportsOperation(0x9115) {
				_, _, _ = client.SendOperation(0x9115, nil, 1)
			}
			snap, err := canon.ReadCounters(client)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, apiResponse{
					Error:         fmt.Sprintf("读取快门失败: %v", err),
					DiagnosticLog: res.DiagnosticLog,
				})
				return
			}
			res.HasShutter = true
			res.ShutterCount = snap.ShutterCount
			res.HasMirror = snap.HasMirror
			res.MirrorCount = snap.MirrorCount
		}

		writeJSON(w, http.StatusOK, res)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func openBrowser(url string) {
	time.Sleep(250 * time.Millisecond)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
