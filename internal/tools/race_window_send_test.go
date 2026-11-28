package tools

import "testing"

func TestBuildRaceSend_DefaultPortFollowsTLS(t *testing.T) {
	req := []RaceRequestInput{{Raw: "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n"}}

	t.Run("default TLS true uses port 443", func(t *testing.T) {
		target, _, err := buildRaceSend(RaceWindowSendInput{
			Host:     "example.com",
			Requests: req,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !target.TLS || target.Port != 443 {
			t.Errorf("got TLS=%v Port=%d, want TLS=true Port=443", target.TLS, target.Port)
		}
	})

	t.Run("TLS false defaults to port 80", func(t *testing.T) {
		tlsFalse := false
		target, _, err := buildRaceSend(RaceWindowSendInput{
			Host:     "example.com",
			Tls:      &tlsFalse,
			Requests: req,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if target.TLS || target.Port != 80 {
			t.Errorf("got TLS=%v Port=%d, want TLS=false Port=80", target.TLS, target.Port)
		}
	})

	t.Run("explicit port preserved", func(t *testing.T) {
		tlsFalse := false
		target, _, err := buildRaceSend(RaceWindowSendInput{
			Host:     "example.com",
			Port:     8080,
			Tls:      &tlsFalse,
			Requests: req,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if target.Port != 8080 {
			t.Errorf("got Port=%d, want 8080", target.Port)
		}
	})
}
