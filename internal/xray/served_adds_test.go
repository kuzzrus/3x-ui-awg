package xray

import "testing"

func TestServedAddsCountsRecordedAdditions(t *testing.T) {
	process := NewProcess(&Config{})
	if got := process.ServedAdds(); got != 0 {
		t.Fatalf("a new core counted %d additions", got)
	}
	user := map[string]any{"email": "a@x", "id": "11111111-1111-4111-8111-111111111111"}
	process.RecordServedUser("vless", "vless", user)
	process.RecordServedUser("vless", "vless", user)
	if got := process.ServedAdds(); got != 2 {
		t.Fatalf("ServedAdds = %d after two recorded additions, want 2", got)
	}
	process.RecordServedUser("vless", "vless", map[string]any{"id": "11111111-1111-4111-8111-111111111111"})
	process.RecordServedUser("", "vless", user)
	if got := process.ServedAdds(); got != 2 {
		t.Fatalf("ServedAdds = %d after records that name no email or no inbound, want 2", got)
	}
	var missing *Process
	if got := missing.ServedAdds(); got != 0 {
		t.Fatalf("a missing core counted %d additions", got)
	}
}
