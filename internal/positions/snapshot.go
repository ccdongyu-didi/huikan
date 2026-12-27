package positions

type PositionDetails struct {
	Symbol     string   `json:"symbol,omitempty"`
	PutCall    string   `json:"putCall,omitempty"`
	Expiry     string   `json:"expiry,omitempty"`
	Strike     float64  `json:"strike,omitempty"`
	Cost       *float64 `json:"cost,omitempty"`
	Unrealized *float64 `json:"unrealized,omitempty"`
	Basis      *float64 `json:"basis,omitempty"`
	Value      *float64 `json:"value,omitempty"`
}

type Position struct {
	PositionDetails
	Quantity   float64  `json:"quantity"`
	Multiplier float64  `json:"multiplier"`
	Mark       *float64 `json:"mark,omitempty"`
}

type Snapshot struct {
	Account   string              `json:"account"`
	Date      string              `json:"date"`
	Positions map[string]Position `json:"positions"`
}
