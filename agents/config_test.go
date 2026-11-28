package agents

import "testing"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestConfigFrom(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		enabled bool
		socket  string
		wantErr bool
	}{
		{"unset", nil, false, DefaultSocket, false},
		{"false", map[string]string{envEnable: "false"}, false, DefaultSocket, false},
		{"garbage", map[string]string{envEnable: "yes please"}, false, DefaultSocket, true},
		{"default socket", map[string]string{envEnable: "true"}, true, DefaultSocket, false},
		{"custom socket", map[string]string{envEnable: "1", envSocket: "/srv/fbhub/ctl.sock"}, true, "/srv/fbhub/ctl.sock", false},
		{"relative socket", map[string]string{envEnable: "true", envSocket: "run/ctl.sock"}, false, DefaultSocket, true},
		{"unclean socket", map[string]string{envEnable: "true", envSocket: "/run/../tmp/ctl.sock"}, false, DefaultSocket, true},
	}
	for _, c := range cases {
		cfg, err := configFrom(env(c.env))
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v", c.name, err)
		}
		if cfg.Enabled != c.enabled || cfg.Socket != c.socket {
			t.Errorf("%s: got enabled=%t socket=%q", c.name, cfg.Enabled, cfg.Socket)
		}
	}
}

func TestValidators(t *testing.T) {
	if !ValidAgentID("abcdefghijklmnopqrstuvwxyz") || ValidAgentID("ABCDEFGHIJKLMNOPQRSTUVWXYZ") || ValidAgentID("abc") {
		t.Error("ValidAgentID")
	}
	if !ValidTokenID("abcdefgh23456723") || ValidTokenID("abcdefgh2345672") || ValidTokenID("abcdefgh2345671!") {
		t.Error("ValidTokenID")
	}
	good := "sha256:" + "A1+/" + "bcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN"[:39]
	if !ValidPin(good) || ValidPin("sha256:short") || ValidPin("md5:"+good[7:]) || ValidPin(good+"=") {
		t.Errorf("ValidPin(%q)", good)
	}
}
