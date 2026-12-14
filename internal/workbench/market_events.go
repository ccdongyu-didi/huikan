package workbench

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type marketEvent struct {
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	Source      string    `json:"source"`
	Topic       string    `json:"topic"`
	Kind        string    `json:"kind"`
	PublishedAt time.Time `json:"publishedAt"`
}

type marketEventFeed struct {
	source, topic, url string
	keywords           []string
}

var marketEventFeeds = []marketEventFeed{
	{source: "美联储", topic: "rates", url: "https://www.federalreserve.gov/feeds/press_monetary.xml"},
	{source: "日本央行", topic: "rates", url: "https://www.boj.or.jp/en/rss/whatsnew.xml",
		keywords: []string{"monetary policy", "policy meeting", "policy rate", "measures for monetary", "governor ueda"}},
	{source: "NVIDIA", topic: "companies", url: "https://nvidianews.nvidia.com/cats/press_release.xml"},
	{topic: "rates", url: marketNewsURL(`("Bank of Japan" OR "Federal Reserve" OR "interest rates") (site:reuters.com OR site:apnews.com OR site:ft.com OR site:cnbc.com)`)},
	{topic: "companies", url: marketNewsURL(`(Nvidia OR "Jensen Huang" OR "tech stocks" OR "semiconductor") (site:reuters.com OR site:apnews.com OR site:ft.com OR site:cnbc.com)`)},
	{topic: "macro", url: marketNewsURL(`("stock market" OR "oil prices" OR "tariffs" OR "US jobs" OR "US inflation") (site:reuters.com OR site:apnews.com OR site:ft.com OR site:cnbc.com)`)},
}

const marketEventWindow = 7 * 24 * time.Hour

var marketEventsCache struct {
	sync.Mutex
	checked time.Time
	byFeed  map[string][]marketEvent
	partial bool
}

func marketNewsURL(query string) string {
	values := url.Values{"q": {query + " when:7d"}, "hl": {"en-US"}, "gl": {"US"}, "ceid": {"US:en"}}
	return "https://news.google.com/rss/search?" + values.Encode()
}

func serveMarketEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	marketEventsCache.Lock()
	defer marketEventsCache.Unlock()
	cacheAge := 10 * time.Minute
	if marketEventsCache.partial {
		cacheAge = time.Minute
	}
	now := time.Now()
	if marketEventsCache.byFeed == nil || now.Sub(marketEventsCache.checked) >= cacheAge {
		type update struct {
			url    string
			events []marketEvent
			err    error
		}
		updates := make(chan update, len(marketEventFeeds))
		client, closeClient := marketDataHTTP(r.Context())
		defer closeClient()
		for _, feed := range marketEventFeeds {
			go func(feed marketEventFeed) {
				events, err := loadMarketEventFeed(r.Context(), client, feed, now)
				updates <- update{feed.url, events, err}
			}(feed)
		}
		if marketEventsCache.byFeed == nil {
			marketEventsCache.byFeed = make(map[string][]marketEvent)
		}
		marketEventsCache.partial = false
		for range marketEventFeeds {
			result := <-updates
			if result.err != nil {
				log.Printf("load market event feed %s: %v", result.url, result.err)
				marketEventsCache.partial = true
				continue
			}
			marketEventsCache.byFeed[result.url] = result.events
		}
		marketEventsCache.checked = time.Now()
	}
	events := make([]marketEvent, 0)
	for _, feed := range marketEventFeeds {
		for _, event := range marketEventsCache.byFeed[feed.url] {
			if now.Sub(event.PublishedAt) <= marketEventWindow {
				events = append(events, event)
			}
		}
	}
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].PublishedAt.After(events[j].PublishedAt)
	})
	recent := make([]marketEvent, 0, 9)
	counts := make(map[string]int)
	seen := make(map[string]bool)
	add := func(event marketEvent) {
		titleKey := strings.ToLower(strings.Join(strings.Fields(event.Title), " "))
		if counts[event.Topic] >= 3 || seen[event.URL] || seen[titleKey] {
			return
		}
		recent = append(recent, event)
		seen[event.URL], seen[titleKey] = true, true
		counts[event.Topic]++
	}
	for _, event := range events {
		if event.Kind == "official" && counts[event.Topic] == 0 {
			add(event)
		}
	}
	for _, event := range events {
		add(event)
	}
	sort.SliceStable(recent, func(i, j int) bool {
		return recent[i].PublishedAt.After(recent[j].PublishedAt)
	})
	writeJSON(w, http.StatusOK, struct {
		Events  []marketEvent `json:"events"`
		Partial bool          `json:"partial"`
	}{recent, marketEventsCache.partial})
}

func marketDataHTTP(ctx context.Context) (*http.Client, func()) {
	if runtime.GOOS != "darwin" {
		return snapshotHTTP, func() {}
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		if os.Getenv(key) != "" {
			return snapshotHTTP, func() {}
		}
	}
	output, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return snapshotHTTP, func() {}
	}
	settings := make(map[string]string)
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(line, " : ")
		if ok {
			settings[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	host := settings["HTTPSProxy"]
	port, err := strconv.Atoi(settings["HTTPSPort"])
	if settings["HTTPSEnable"] != "1" || host == "" || err != nil || port < 1 || port > 65535 {
		return snapshotHTTP, func() {}
	}
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port))}
	transport := snapshotHTTP.Transport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxy)
	return &http.Client{Timeout: snapshotHTTP.Timeout, Transport: transport}, transport.CloseIdleConnections
}

func loadMarketEventFeed(ctx context.Context, client *http.Client, feed marketEventFeed, now time.Time) ([]marketEvent, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, feed.url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/rss+xml, application/xml, text/xml")
	request.Header.Set("User-Agent", "Mozilla/5.0")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("market events feed HTTP %d", response.StatusCode)
	}
	return readMarketEvents(io.LimitReader(response.Body, 8<<20), feed, now)
}

func readMarketEvents(source io.Reader, feed marketEventFeed, now time.Time) ([]marketEvent, error) {
	decoder := xml.NewDecoder(source)
	events := make([]marketEvent, 0)
	var rss bool
	for items := 0; items < 35 && len(events) < 6; {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if element.Name.Local == "rss" {
			rss = true
		}
		if !rss || element.Name.Local != "item" {
			continue
		}
		items++
		var item struct {
			Title   string `xml:"title"`
			Link    string `xml:"link"`
			PubDate string `xml:"pubDate"`
			Source  string `xml:"source"`
		}
		if err := decoder.DecodeElement(&item, &element); err != nil {
			return nil, err
		}
		published, err := http.ParseTime(strings.TrimSpace(item.PubDate))
		if err != nil {
			published, err = time.Parse(time.RFC1123Z, strings.TrimSpace(item.PubDate))
		}
		if err != nil || published.After(now.Add(time.Hour)) || now.Sub(published) > marketEventWindow {
			continue
		}
		link, err := url.Parse(strings.TrimSpace(item.Link))
		if err != nil || link.Scheme != "https" || link.Hostname() == "" || link.User != nil {
			continue
		}
		title := strings.TrimSpace(item.Title)
		source, kind := feed.source, "official"
		if source == "" {
			source = strings.TrimSpace(item.Source)
			if source == "" {
				continue
			}
			title = strings.TrimSpace(strings.TrimSuffix(title, " - "+source))
			kind = "reported"
		}
		matched := len(feed.keywords) == 0
		lower := strings.ToLower(title)
		for _, word := range feed.keywords {
			matched = matched || strings.Contains(lower, word)
		}
		if !matched || title == "" {
			continue
		}
		if kind == "reported" && (strings.Contains(lower, "rumor") || strings.Contains(lower, "rumour") ||
			strings.Contains(lower, "unconfirmed") || strings.Contains(lower, "speculation")) {
			kind = "unconfirmed"
		}
		events = append(events, marketEvent{title, link.String(), source, feed.topic, kind, published.UTC()})
	}
	if !rss {
		return nil, errors.New("invalid market events RSS")
	}
	return events, nil
}
