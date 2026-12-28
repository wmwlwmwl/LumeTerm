package sshmanager

import (
	"errors"
	"fmt"
	"testing"

	"golang.org/x/crypto/ssh"
)

// 探针的永久放弃计数只应统计真正的部署/脚本故障；通道被占满属于暂时状态，
// 必须识别出来，否则上传结束后监控无法自动恢复。
func TestIsChannelOpenUnavailableError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"open channel error", &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "open failed"}, true},
		{"wrapped open channel error", fmt.Errorf("PROBE_DEPLOY_IO|%w", &ssh.OpenChannelError{Reason: ssh.ResourceShortage, Message: "open failed"}), true},
		{"resource shortage text", errors.New("ssh: rejected: resource shortage (open failed)"), true},
		{"administratively prohibited text", errors.New("ssh: rejected: administratively prohibited (open failed)"), true},
		{"connect failed text", errors.New("ssh: rejected: connect failed (open failed)"), true},
		{"timeout", errors.New("command timed out after 45s"), false},
		{"permission denied", errors.New("PROBE_DEPLOY_IO|permission denied"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isChannelOpenUnavailableError(tc.err); got != tc.want {
				t.Fatalf("isChannelOpenUnavailableError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
