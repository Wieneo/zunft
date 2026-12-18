package gfm

import "testing"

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
