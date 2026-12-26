package services

import (
	"encoding/binary"
	"testing"
)

func TestShortcutShellArguments(t *testing.T) {
	// ID list, LinkInfo, optional name, relative path and working directory.
	b := make([]byte, 76+4+28)
	copy(b, "\x4c\x00\x00\x00\x01\x14\x02\x00\x00\x00\x00\x00\xc0\x00\x00\x00\x00\x00\x00\x46")
	b[20], b[76], b[80] = 0xff, 2, 28
	const key = "0123456789abcdef0123456789abcdef"
	for _, s := range []string{"Film", "pkp.exe", `C:\Program Files\PKP`, "--pkp-shortcut=" + key} {
		b = binary.LittleEndian.AppendUint16(b, uint16(len(s)))
		for _, r := range s {
			b = binary.LittleEndian.AppendUint16(b, uint16(r))
		}
	}
	if got := shellLinkKey(b); got != key {
		t.Fatalf("got %q", got)
	}
	for i := range b {
		if shellLinkKey(b[:i]) != "" {
			t.Fatalf("accepted truncated argument at %d", i)
		}
	}
	for _, i := range []int{0, 19, 20, 77, 83, 109, len(b) - 1, len(b) - 2, len(b) - 94} {
		b[i] ^= 0xff
		if validShortcutKey(shellLinkKey(b)) {
			t.Fatalf("accepted malformed field at %d", i)
		}
		b[i] ^= 0xff
	}
	b[len(b)-2*(len(shortcutArg)+len(key)+1)]++
	if shellLinkKey(b) != "" || shellLinkKey(append(b, 0, 0)) != key || shellLinkKey(append(b, 1, 0)) != "" {
		t.Fatal("only a single counted terminator is allowed")
	}
}
