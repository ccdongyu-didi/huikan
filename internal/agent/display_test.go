package agent

import "testing"

func TestDisplayPriority(t *testing.T) {
	for text, want := range map[string]string{"定位并画图": "chart", "打开交易记录": "trades", "定位": "locate", "统计收益": ""} {
		if got := ResultAction(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}
