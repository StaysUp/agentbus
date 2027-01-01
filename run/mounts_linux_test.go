package run

import (
	"slices"
	"testing"
)

func TestFarMountsOf(t *testing.T) {
	got := farMountsOf("36 35 98:0 / / rw,noatime master:1 - ext4 /dev/root rw\n" +
		"40 36 0:44 / /mnt/a\\040share rw shared:2 - nfs4 host:/a rw\n" +
		"41 36 0:45 / /tmp rw - tmpfs tmpfs rw\n" +
		"42 36 0:46 / /net rw - autofs auto rw\n")
	if want := []string{"/mnt/a share", "/net"}; !slices.Equal(got, want) {
		t.Errorf("far mounts %q, want %q", got, want)
	}
}
