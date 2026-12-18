package restaurant

import (
	"testing"
	"time"

	"github.com/plugimt/transat-backend/utils"
)

func TestParseMenuDate(t *testing.T) {
	now := time.Date(2026, 12, 18, 13, 20, 0, 0, utils.ParisLocation)
	for _, ok := range []string{"2026-12-18", "2026-12-17", "2026-12-11"} {
		if got, err := ParseMenuDate(ok, now); err != nil || got != ok {
			t.Errorf("ParseMenuDate(%q) = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"2026-12-19", "2026-12-10", "18/12/2026", "hier"} {
		if _, err := ParseMenuDate(bad, now); err == nil {
			t.Errorf("ParseMenuDate(%q) should fail", bad)
		}
	}
}
