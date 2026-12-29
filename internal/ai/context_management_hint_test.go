package ai

import "testing"

func TestShouldSkipAIAutoCondenseByContextHint(t *testing.T) {
	cases := []struct {
		name      string
		hint      int
		threshold int
		wantSkip  bool
	}{
		{name: "缺失 hint 走精确路径", hint: 0, threshold: 100000, wantSkip: false},
		{name: "负数 hint 走精确路径", hint: -1, threshold: 100000, wantSkip: false},
		{name: "阈值无效不跳过", hint: 10, threshold: 0, wantSkip: false},
		{name: "明显低于阈值跳过", hint: 50000, threshold: 100000, wantSkip: true},
		{name: "贴近安全边界仍跳过", hint: 84999, threshold: 100000, wantSkip: true},
		{name: "达到安全系数走精确路径", hint: 85000, threshold: 100000, wantSkip: false},
		{name: "超过阈值走精确路径", hint: 120000, threshold: 100000, wantSkip: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldSkipAIAutoCondenseByContextHint(tc.hint, tc.threshold); got != tc.wantSkip {
				t.Fatalf("hint=%d threshold=%d got=%v want=%v", tc.hint, tc.threshold, got, tc.wantSkip)
			}
		})
	}
}
