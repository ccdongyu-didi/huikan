package workbench

import (
	"huikan/internal/httpx"
	"huikan/internal/market"
)

var quotes = market.NewClient(httpx.NewClient())

func (s *service) marketStore() market.Store {
	return market.Store{DB: s.db, Client: quotes, ReadOnly: s.demo}
}
