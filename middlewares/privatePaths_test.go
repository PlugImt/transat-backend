package middlewares

import "testing"

func TestIsPrivatePath(t *testing.T) {
	for path, want := range map[string]bool{
		"/olimtpe": true, "/OLIMTPE/anonymous/reports": true, "/Olimtpe/reports/1": true,
		"/olimtpe-stats": false, "/event/1": false, "/": false,
	} {
		if got := IsPrivatePath(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}
