package ingestion

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

var flexHTTP = httpx.NewClient()

const ibkrFlexEndpoint = "https://ndcdyn.interactivebrokers.com/AccountManagement/FlexWebService/"

var flexDigits = regexp.MustCompile(`^[0-9]+$`)

type FlexCredentials struct {
	Token   string `json:"token"`
	QueryID string `json:"queryId"`
}

type SyncStatus struct {
	Range    *calendar.Range `json:"range,omitempty"`
	SyncedAt time.Time       `json:"syncedAt"`
	Result   ImportResult    `json:"result"`
}

type flexResponse struct {
	XMLName   xml.Name `xml:"FlexStatementResponse"`
	Status    string   `xml:"Status"`
	Reference string   `xml:"ReferenceCode"`
	Code      int      `xml:"ErrorCode"`
}

func historicalFlexRanges(now time.Time) []calendar.Range {
	if location, err := time.LoadLocation("America/New_York"); err == nil {
		now = now.In(location)
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	first := time.Date(today.Year()-4, time.January, 1, 0, 0, 0, 0, time.UTC)
	var periods []calendar.Range
	for end := today.AddDate(0, 0, -1); !end.Before(first); {
		start := end.AddDate(0, 0, -364)
		if start.Before(first) {
			start = first
		}
		periods = append(periods, calendar.Range{From: start.Format(time.DateOnly), To: end.Format(time.DateOnly)})
		end = start.AddDate(0, 0, -1)
	}
	return periods
}

type FlexReportFetcher func(context.Context, FlexCredentials, time.Time, time.Time) ([]byte, error)

func fetchFlexHistoryBatch(ctx context.Context, config FlexCredentials, dates calendar.Range, fetch FlexReportFetcher) ([]byte, error) {
	from, _ := time.Parse(time.DateOnly, dates.From)
	to, _ := time.Parse(time.DateOnly, dates.To)
	var report []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if attempt > 0 {
			pause := time.NewTimer(time.Duration(attempt) * 15 * time.Second)
			select {
			case <-ctx.Done():
				pause.Stop()
				return nil, ctx.Err()
			case <-pause.C:
			}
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

func downloadFlexReport(ctx context.Context, config FlexCredentials, from, to time.Time) ([]byte, error) {
	upstream, closeClient := httpx.WithSystemProxy(ctx, flexHTTP)
	defer closeClient()
	return FetchFlexReport(ctx, upstream, ibkrFlexEndpoint, config, from, to, 3*time.Second)
}

var (
	errFlexTemporary   = errors.New("IBKR Flex 服务暂时不可用")
	ErrFlexUnavailable = errors.New("IBKR 尚无该区间的报表（错误码 1003）")
	errFlexForbidden   = errors.New("IBKR Flex 服务返回 HTTP 403")
)

func FetchFlexReport(ctx context.Context, client *http.Client, endpoint string, config FlexCredentials, from, to time.Time, poll time.Duration) ([]byte, error) {
	// Never forward a token to an upstream-supplied URL (including redirects).
	transport := *client
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	params := url.Values{"t": {config.Token}, "q": {config.QueryID}, "v": {"3"}, "fd": {from.Format("20060102")}, "td": {to.Format("20060102")}}
	fetch := func(path string) ([]byte, error) {
		if path == "SendRequest" && endpoint == ibkrFlexEndpoint {
			if err := waitForToken(ctx, config.Token); err != nil {
				return nil, err
			}
		}
		if check, ok := ctx.Value(outboundCheck{}).(func() error); ok {
			if err := check(); err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path+"?"+params.Encode(), nil)
		if err != nil {
			return nil, errors.New("无法构建 IBKR 请求")
		}
		req.Header.Set("User-Agent", "Go/1.23 (Huikan)")
		res, err := transport.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w：连接失败或超时", errFlexTemporary)
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			return nil, &flexResponseError{res.StatusCode, fmt.Errorf("%w（HTTP %d）", errFlexTemporary, res.StatusCode)}
		}
		if res.StatusCode == http.StatusForbidden {
			return nil, errFlexForbidden
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("IBKR Flex 服务返回 HTTP %d", res.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, UploadLimit+1))
		if err != nil {
			return nil, errors.New("读取 IBKR 报表失败")
		}
		if len(data) > UploadLimit {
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
			if ctx.Err() != nil {
				return nil, &flexResponseError{1019, fmt.Errorf("%w：等待报表超时", errFlexTemporary)}
			}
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
			return nil, &flexResponseError{1019, fmt.Errorf("%w：报表仍在生成", errFlexTemporary)}
		case <-timer.C:
		}
	}
}

func flexReason(code int) error {
	switch code {
	case 1001, 1004, 1005, 1006, 1007, 1008, 1009, 1018, 1021:
		return fmt.Errorf("%w（错误码 %d）", errFlexTemporary, code)
	case 1003:
		return fmt.Errorf("%w。若结束日期是今天，请改为昨天后重试", ErrFlexUnavailable)
	case 1012, 1015:
		return fmt.Errorf("IBKR Flex Token 已过期或无效（错误码 %d），请在「管理连接」中更换 Token", code)
	case 1014:
		return errors.New("IBKR Flex Query ID 无效（错误码 1014），请核对券商门户后在「管理连接」中修改报表 ID")
	default:
		return errors.New("IBKR 未能生成或提供报表，请检查连接和报表设置")
	}
}
