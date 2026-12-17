package agent

import (
	"encoding/json"
	"net/http"
	"os"

	"qdpanel/internal/httpx"
	"qdpanel/internal/ptyx"
	"qdpanel/internal/ws"
)

func (a *Agent) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	conn, err := ws.Upgrade(w, r)
	if err != nil {
		httpx.StatusErr(w, http.StatusBadRequest, http.StatusBadRequest, err.Error())
		return
	}
	shell := "/bin/sh"
	args := []string{}
	if _, err := os.Stat("/bin/bash"); err == nil {
		shell = "/bin/bash"
		args = []string{"-l"}
	}
	env := append(os.Environ(), "TERM=xterm-256color")
	cwd, _ := os.UserHomeDir()
	pty, err := ptyx.Start(append([]string{shell}, args...), env, cwd)
	if err != nil {
		_ = conn.WriteText("\r\nfailed to start shell: " + err.Error() + "\r\n")
		_ = conn.Close()
		return
	}
	defer pty.Close()
	defer conn.Close()

	done := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := pty.Read(buf)
			if n > 0 {
				if werr := conn.WriteMessage(ws.OpBinary, buf[:n]); werr != nil {
					close(done)
					return
				}
			}
			if err != nil {
				close(done)
				_ = conn.Close()
				return
			}
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if len(data) == 0 {
			continue
		}
		if data[0] == '{' {
			var ctl struct {
				Type string `json:"type"`
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			}
			if json.Unmarshal(data, &ctl) == nil && ctl.Type == "resize" {
				_ = pty.Resize(ctl.Cols, ctl.Rows)
				continue
			}
		}
		if _, err := pty.Write(data); err != nil {
			return
		}
	}
}
