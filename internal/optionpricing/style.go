package optionpricing

func DefaultStyle(symbol string) string {
	switch symbol {
	case "SPX", "XSP", "RUT", "MRUT", "NDX", "XND", "VIX", "VIXW", "DJX":
		return "european"
	default:
		return "american"
	}
}
