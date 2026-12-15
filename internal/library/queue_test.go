package library

import (
	"testing"

	"github.com/pridkett/mediagen/internal/errs"
)

func TestJudge(t *testing.T) {
	for _, c := range []struct {
		err         *errs.Error
		again, stop bool
	}{
		{errs.New(errs.Upstream, "slow down").With("status", 429), true, false},
		{errs.New(errs.Upstream, "busy").With("status", 503), true, false},
		{errs.New(errs.Upstream, "no").With("status", 429).Hint("the app key's budget is used up"), false, true},
		{errs.New(errs.Upstream, "pay").With("status", 402), false, true},
		{errs.New(errs.Auth, "bad key").With("status", 401), false, true},
		{errs.New(errs.Network, "timed out"), false, false}, // it may have been made
		{errs.New(errs.Upstream, "oops").With("status", 500), false, false},
	} {
		if again, stop := judge(c.err); again != c.again || stop != c.stop {
			t.Errorf("%s: again %v, stop %v", c.err.Message, again, stop)
		}
	}
}
