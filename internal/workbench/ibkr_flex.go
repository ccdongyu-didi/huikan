package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const ibkrFlexEndpoint = "https://ndcdyn.interactivebrokers.com/AccountManagement/FlexWebService/"

var flexDigits = regexp.MustCompile(`^[0-9]+$`)

type flexCredentials struct {
	Token   string `json:"token"`
	QueryID string `json:"queryId"`
}

type ibkrSyncStatus struct {
	Range    *reviewRange     `json:"range,omitempty"`
	SyncedAt time.Time        `json:"syncedAt"`
	Result   ibkrImportResult `json:"result"`
}

const ibkrSyncStatusSchema = `CREATE TABLE IF NOT EXISTS ibkr_sync_status (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	payload TEXT NOT NULL
)`

const ibkrImportHistorySchema = `
	CREATE TABLE IF NOT EXISTS ibkr_import_history (
		id INTEGER PRIMARY KEY,
		source TEXT NOT NULL,
		payload TEXT NOT NULL
	);
	INSERT INTO ibkr_import_history (id, source, payload)
		SELECT 0, 'sync', payload FROM ibkr_sync_status
		WHERE NOT EXISTS (SELECT 1 FROM ibkr_import_history WHERE source = 'sync');
`

func (s *service) getIBKRImportHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rows, err := s.db.QueryContext(r.Context(), `SELECT payload FROM ibkr_import_history ORDER BY id DESC LIMIT 20`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取导入记录")
		return
	}
	defer rows.Close()
	history := make([]json.RawMessage, 0, 20)
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil || !json.Valid([]byte(payload)) {
			writeError(w, http.StatusInternalServerError, "无法读取导入记录")
			return
		}
		history = append(history, json.RawMessage(payload))
	}
	if rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "无法读取导入记录")
		return
	}
	writeJSON(w, http.StatusOK, history)
}

func (s *service) getIBKRSyncStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var payload string
	err := s.db.QueryRowContext(r.Context(), `SELECT payload FROM ibkr_sync_status WHERE id = 1`).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 IBKR 同步状态")
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(payload))
}

func loadFlexCredentials() flexCredentials {
	var config flexCredentials
	if content, err := os.ReadFile("data/ibkr-flex.json"); err == nil {
		_ = json.Unmarshal(content, &config)
	}
	if token, id := os.Getenv("IBKR_FLEX_TOKEN"), os.Getenv("IBKR_FLEX_QUERY_ID"); token != "" || id != "" {
		config = flexCredentials{token, id}
	}
	config.Token, config.QueryID = strings.TrimSpace(config.Token), strings.TrimSpace(config.QueryID)
	return config
}

func (s *service) syncIBKR(w http.ResponseWriter, r *http.Request) {
	s.withFlexReport(w, r, loadFlexCredentials(), "请先在本机配置 IBKR Flex Token 和 Query ID，见 README", s.importFlexTrades)
}

func (s *service) withFlexReport(w http.ResponseWriter, r *http.Request, config flexCredentials, configError string, consume func(http.ResponseWriter, *http.Request, []byte, reviewRange)) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-IBKR-Import") != "1" {
		writeError(w, http.StatusBadRequest, "请通过成交导入页面同步 IBKR")
		return
	}
	dates, err := decodeFlexSyncRange(w, r, reviewRange{})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	from, _ := time.Parse(time.DateOnly, dates.From)
	to, _ := time.Parse(time.DateOnly, dates.To)
	if !flexDigits.MatchString(config.Token) || !flexDigits.MatchString(config.QueryID) {
		writeError(w, http.StatusServiceUnavailable, configError)
		return
	}
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeError(w, http.StatusInternalServerError, "无法启动 IBKR 同步")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	report, err := downloadFlexReport(ctx, config, from, to)
	if err != nil {
		status := http.StatusBadGateway
		if ctx.Err() == context.DeadlineExceeded {
			status = http.StatusGatewayTimeout
		}
		writeError(w, status, err.Error())
		return
	}
	consume(w, r.WithContext(ctx), report, dates)
}

// An omitted range can use a caller-provided default. Explicit ranges are always validated.
func decodeFlexSyncRange(w http.ResponseWriter, r *http.Request, fallback reviewRange) (reviewRange, error) {
	var dates reviewRange
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	var extra any
	err := decoder.Decode(&dates)
	allowDefault := fallback.From != "" && fallback.To != ""
	if !(allowDefault && errors.Is(err, io.EOF)) &&
		(err != nil || !errors.Is(decoder.Decode(&extra), io.EOF)) {
		return reviewRange{}, errors.New("同步日期格式无效")
	}
	if allowDefault && dates.From == "" && dates.To == "" {
		return fallback, nil
	}
	from, fromErr := time.Parse(time.DateOnly, dates.From)
	to, toErr := time.Parse(time.DateOnly, dates.To)
	if fromErr != nil || toErr != nil || from.After(to) || to.Sub(from) > 364*24*time.Hour {
		return reviewRange{}, errors.New("请选择有效起止日期，单次最多同步 365 天")
	}
	return dates, nil
}

func (s *service) importFlexTrades(w http.ResponseWriter, r *http.Request, report []byte, dates reviewRange) {
	seen := make(map[[2]string]ibkrExecution)
	fills, skipped, err := parseIBKR(report, seen)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, fill := range fills {
		if fill.item.Date < dates.From || fill.item.Date > dates.To {
			writeError(w, http.StatusBadGateway, "IBKR 报表包含请求区间外的成交，请核对 Flex Query 日期设置")
			return
		}
	}
	s.finishIBKRImport(w, r, fills, seen, ibkrImportResult{Skipped: skipped}, &dates)
}

type flexResponse struct {
	XMLName   xml.Name `xml:"FlexStatementResponse"`
	Status    string   `xml:"Status"`
	Reference string   `xml:"ReferenceCode"`
	Code      int      `xml:"ErrorCode"`
}

func historicalFlexRanges(now time.Time) []reviewRange {
	if location, err := time.LoadLocation("America/New_York"); err == nil {
		now = now.In(location)
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	first := time.Date(today.Year()-4, time.January, 1, 0, 0, 0, 0, time.UTC)
	var periods []reviewRange
	for end := today.AddDate(0, 0, -1); !end.Before(first); {
		start := end.AddDate(0, 0, -364)
		if start.Before(first) {
			start = first
		}
		periods = append(periods, reviewRange{From: start.Format(time.DateOnly), To: end.Format(time.DateOnly)})
		end = start.AddDate(0, 0, -1)
	}
	return periods
}

type flexReportFetcher func(context.Context, flexCredentials, time.Time, time.Time) ([]byte, error)

func fetchFlexHistoryBatch(ctx context.Context, config flexCredentials, dates reviewRange, fetch flexReportFetcher) ([]byte, error) {
	from, _ := time.Parse(time.DateOnly, dates.From)
	to, _ := time.Parse(time.DateOnly, dates.To)
	var report []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 15 * time.Second)
		}
		batchCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
		report, err = fetch(batchCtx, config, from, to)
		cancel()
		if !errors.Is(err, errFlexTemporary) {
			break
		}
	}
	return report, err
}

func downloadFlexReport(ctx context.Context, config flexCredentials, from, to time.Time) ([]byte, error) {
	upstream, closeClient := marketDataHTTP(ctx)
	defer closeClient()
	client := *upstream
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return fetchFlexReport(ctx, &client, ibkrFlexEndpoint, config, from, to, 3*time.Second)
}

var (
	errFlexTemporary   = errors.New("IBKR Flex 服务暂时不可用")
	errFlexUnavailable = errors.New("IBKR 尚无该区间的报表（错误码 1003）")
	errFlexForbidden   = errors.New("IBKR Flex 服务返回 HTTP 403")
)

func fetchFlexReport(ctx context.Context, client *http.Client, endpoint string, config flexCredentials, from, to time.Time, poll time.Duration) ([]byte, error) {
	params := url.Values{"t": {config.Token}, "q": {config.QueryID}, "v": {"3"}, "fd": {from.Format("20060102")}, "td": {to.Format("20060102")}}
	fetch := func(path string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path+"?"+params.Encode(), nil)
		if err != nil {
			return nil, errors.New("无法构建 IBKR 请求")
		}
		req.Header.Set("User-Agent", "Go/1.23 (Huikan)")
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w：连接失败或超时", errFlexTemporary)
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			return nil, fmt.Errorf("%w（HTTP %d）", errFlexTemporary, res.StatusCode)
		}
		if res.StatusCode == http.StatusForbidden {
			return nil, errFlexForbidden
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("IBKR Flex 服务返回 HTTP %d", res.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, ibkrUploadLimit+1))
		if err != nil {
			return nil, errors.New("读取 IBKR 报表失败")
		}
		if len(data) > ibkrUploadLimit {
			return nil, errors.New("IBKR 报表超过 20 MiB，请缩小同步区间")
		}
		return data, nil
	}
	data, err := fetch("SendRequest")
	if err != nil {
		return nil, err
	}
	var ack flexResponse
	if xml.Unmarshal(data, &ack) != nil {
		return nil, errors.New("无法识别 IBKR Flex 请求响应")
	}
	if strings.TrimSpace(ack.Status) != "Success" {
		return nil, flexError(ack.Code)
	}
	reference := strings.TrimSpace(ack.Reference)
	if !flexDigits.MatchString(reference) {
		return nil, errors.New("IBKR 未返回有效报表编号")
	}
	params = url.Values{"t": {config.Token}, "q": {reference}, "v": {"3"}}
	for {
		data, err = fetch("GetStatement")
		if err != nil {
			return nil, err
		}
		var root struct{ XMLName xml.Name }
		if xml.Unmarshal(data, &root) != nil {
			return nil, errors.New("IBKR 返回了无效报表")
		}
		if root.XMLName.Local == "FlexQueryResponse" {
			return data, nil
		}
		var status flexResponse
		if xml.Unmarshal(data, &status) != nil {
			return nil, errors.New("无法识别 IBKR 报表响应")
		}
		if status.Code != 1019 {
			return nil, flexError(status.Code)
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("%w：报表仍在生成", errFlexTemporary)
		case <-timer.C:
		}
	}
}

func flexError(code int) error {
	switch code {
	case 1001, 1004, 1005, 1006, 1007, 1008, 1009, 1018, 1021:
		return fmt.Errorf("%w（错误码 %d）", errFlexTemporary, code)
	case 1003:
		return fmt.Errorf("%w。若结束日期是今天，请改为昨天后重试", errFlexUnavailable)
	case 1012, 1015:
		return fmt.Errorf("IBKR Flex Token 已过期或无效（错误码 %d）", code)
	case 1014:
		return errors.New("IBKR Flex Query ID 无效（错误码 1014），请核对券商门户中的报表 ID")
	default:
		return fmt.Errorf("IBKR 未能生成或提供报表（错误码 %d）", code)
	}
}
