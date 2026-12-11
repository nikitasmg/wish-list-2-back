package persistent

import "testing"

func TestValidGiftChat(t *testing.T) {
	for _, url := range []string{"", "https://t.me/abcd", "https://t.me/+abcdefghijk", "https://t.me/joinchat/abcdefghijk"} {
		if !ValidGiftChat(url) {
			t.Errorf("rejected %q", url)
		}
	}
	for _, url := range []string{"http://t.me/abcd", "https://evil.org/abcd", "https://t.me.evil.org/abcd", "https://u@t.me/abcd", "https://t.me:443/abcd", "https://t.me/abcd?secret=x", "https://t.me/abcd#x", "https://t.me/%61bcd", "javascript:alert(1)", "https://t.me/abcd/extra", "https://t.me/"} {
		if ValidGiftChat(url) {
			t.Errorf("accepted %q", url)
		}
	}
}
