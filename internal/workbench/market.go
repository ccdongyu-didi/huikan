package workbench

import (
	"huikan/internal/httpx"
	"huikan/internal/market"
)

var snapshotHTTP = httpx.NewClient()
var quotes = market.NewClient(snapshotHTTP)

func (s *service) marketStore() market.Store {
	return market.Store{DB: s.db, Client: quotes, ReadOnly: s.demo}
}
