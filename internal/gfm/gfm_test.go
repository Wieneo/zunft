package gfm

import (
	"os"
	"path"
	"testing"
)

func TestAtWork(t *testing.T) {
	if got := AtWork("🔧", false); got != "🔧" {
		t.Errorf("not moving: %q", got)
	}
	want := `### <img src="https://zunft-org.github.io/zunft/github/working.svg" width="24" height="24" alt="🔧"> Zunft is fixing` + "\n\n"
	if got := Title(AtWork("🔧", true), "Zunft is fixing"); got != want {
		t.Errorf("moving: %q, want %q", got, want)
	}
	// The picture is the file the docs site publishes at that address.
	if _, err := os.Stat("../../docs/public/github/" + path.Base(Mark)); err != nil {
		t.Errorf("the mark isn't where the docs site publishes it from: %v", err)
	}
}

func TestStepsAndBar(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{Steps(0, "", "Fix", "Push", "CI"), "\n\n**⏳ Fix** → Push → CI"},
		{Steps(1, " waits for an ack", "Fix", "Push", "CI"), "\n\n✅ Fix → **⏳ Push waits for an ack** → CI"},
		{Steps(3, "", "Fix", "Push", "CI"), "\n\n✅ Fix → ✅ Push → ✅ CI"},
		{Bar(3, 7), "▰▰▰▰▱▱▱▱▱▱"},
		{Bar(0, 7), "▱▱▱▱▱▱▱▱▱▱"},
		{Bar(9, 7), "▰▰▰▰▰▰▰▰▰▰"},
		{Bar(1, 0), ""},
		{Fold("More", "  "), ""},
		{Fold("More", "text"), "\n\n<details>\n<summary>More</summary>\n\ntext\n\n</details>"},
		{Important("a\nb"), "\n\n> [!IMPORTANT]\n> a\n> b"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}
