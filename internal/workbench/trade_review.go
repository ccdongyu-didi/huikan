package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"

	"huikan/internal/agent"
)

//go:embed trade_review.py
var tradeReviewScript string

const tradeReviewPython = "data/devtools/trade-review-env/bin/python"

func tradeReviewAvailable() bool {
	for _, path := range []string{tradeReviewPython, "data/devtools/trade-review/skill-trade-review/scripts/review.py"} {
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

var tradeReviewSlots = make(chan struct{}, 2)

func runTradeReview(ctx context.Context, samples []agent.ReviewSample) (string, error) {
	if len(samples) == 0 {
		return "", errors.New("缺少已知复盘样本")
	}
	data, err := json.Marshal(samples)
	if err != nil {
		return "", err
	}
	select {
	case tradeReviewSlots <- struct{}{}:
		defer func() { <-tradeReviewSlots }()
	default:
		return "", errors.New("复盘任务繁忙，请稍后重试")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tradeReviewPython, "-IB", "-X", "utf8", "-c", tradeReviewScript)
	cmd.Env = []string{"OPENBLAS_NUM_THREADS=1", "REVIEW_LLM_DISABLED=1"}
	cmd.Stdin = bytes.NewReader(data)
	report, err := cmd.Output()
	if err != nil {
		return "", errors.New("QuantSkills 复盘失败，请检查本地 Python 环境或缩小日期范围")
	}
	return string(report), nil
}
