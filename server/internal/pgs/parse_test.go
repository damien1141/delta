package pgs

import (
	"os"
	"testing"
)

func TestParseShowData(t *testing.T) {
	b, err := os.ReadFile("/tmp/pgstest/packets.txt")
	if err != nil {
		t.Skip("no dump file")
	}
	packets, err := parseShowData(string(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("parsed %d packets", len(packets))
	if len(packets) > 0 {
		t.Logf("first: pts=%v len=%d", packets[0].Pts, len(packets[0].Data))
		t.Logf("first bytes: %x", packets[0].Data[:16])
	}
	if len(packets) < 100 {
		t.Errorf("expected many packets, got %d", len(packets))
	}
}
