package ingestion

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"huikan/internal/httpx"
)

// Decode strictly. In particular a JSON null must never mean "remove this
// report", and a duplicated key must not change what the user approved.
func decodeFlexPatch(r io.Reader) (map[string]string, bool) {
	d := json.NewDecoder(r)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	patch := map[string]string{}
	for d.More() {
		name, err := d.Token()
		if err != nil {
			return nil, false
		}
		key, ok := name.(string)
		if !ok {
			return nil, false
		}
		if _, exists := patch[key]; exists {
			return nil, false
		}
		var value *string
		if d.Decode(&value) != nil || value == nil {
			return nil, false
		}
		patch[key] = *value
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(patch) == 0 {
		return nil, false
	}
	_, err := d.Token()
	return patch, err == io.EOF
}

func (s *Service) HandleFlexConfig(w http.ResponseWriter, r *http.Request) {
	s.HandleFlexConfigWithDisconnect(w, r, nil)
}
func (s *Service) HandleFlexConfigWithDisconnect(w http.ResponseWriter, r *http.Request, disconnected func()) {
	w.Header().Set("Cache-Control", "no-store")
	migrate := r.URL.Path == "/api/ibkr/flex-config/migrate"
	if s.flex.binding == "" || migrate && s.flex.binding != adminBinding {
		httpx.WriteError(w, 403, errFlexDenied.Error())
		return
	}
	if r.URL.RawQuery != "" {
		httpx.WriteError(w, 400, "连接接口不接受地址参数")
		return
	}
	if migrate {
		if r.Method != http.MethodPost {
			httpx.MethodNotAllowed(w, http.MethodPost)
			return
		}
	} else {
		switch r.Method {
		case http.MethodGet:
			status, err := s.connectionStatus(r.Context())
			if err != nil {
				httpx.WriteError(w, 503, err.Error())
				return
			}
			httpx.WriteJSON(w, 200, status)
			return
		case http.MethodPut, http.MethodDelete:
		default:
			httpx.MethodNotAllowed(w, http.MethodGet, http.MethodPut, http.MethodDelete)
			return
		}
	}
	header := r.Header.Get("X-Flex-Revision")
	revision, err := strconv.ParseInt(header, 10, 64)
	if len(r.Header.Values("X-Flex-Revision")) != 1 || err != nil || revision < 0 || strconv.FormatInt(revision, 10) != header {
		httpx.WriteError(w, 400, "缺少有效的连接版本，请刷新后再提交")
		return
	}
	edit := flexEdit{revision: revision, migrate: migrate, disconnect: r.Method == http.MethodDelete}
	if r.Method == http.MethodPut {
		var ok bool
		edit.patch, ok = decodeFlexPatch(http.MaxBytesReader(w, r.Body, 4096))
		if !ok {
			httpx.WriteError(w, 400, "请提交有效的连接配置，字段须为字符串")
			return
		}
	} else if r.Body != nil {
		data, err := io.ReadAll(io.LimitReader(r.Body, 1))
		if err != nil || len(data) > 0 {
			httpx.WriteError(w, 400, "此操作不接受请求内容")
			return
		}
	}
	if err := s.editConnection(r.Context(), edit); err != nil {
		code := http.StatusBadRequest
		switch err {
		case errFlexRevision, errFlexBusy:
			code = http.StatusConflict
		case errFlexKey, errFlexStorage, errFlexLocked:
			code = http.StatusServiceUnavailable
		case errFlexDenied:
			code = http.StatusForbidden
		}
		httpx.WriteError(w, code, err.Error())
		return
	}
	if edit.disconnect && disconnected != nil {
		disconnected()
	}
	w.WriteHeader(http.StatusNoContent)
}
