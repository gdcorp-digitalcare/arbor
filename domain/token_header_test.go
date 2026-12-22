package domain_test

import (
	"testing"

	"github.com/loaapp/arbor/domain"
)

func TestTheTokenHeaderRule(t *testing.T) {
	for _, ok := range []string{"X-Workspace-Token", "x-token", "Workspace-Token-2"} {
		if r := domain.TokenHeaderRefusal(ok); r != "" {
			t.Errorf("%q refused: %s", ok, r)
		}
	}
	for _, bad := range []string{"", "X Token", "X-Token\r\nX-Evil: 1", "Authorization", "authorization", "Content-Type", "content-length", "Accept", "Host",
		"Connection", "Transfer-Encoding", "Cookie", "X-Amz-Date", "X-Amz-Security-Token", "User-Agent", "Proxy-Authorization", "X-Forwarded-For", "Te",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if domain.TokenHeaderRefusal(bad) == "" {
			t.Errorf("%q was accepted", bad)
		}
	}
}
