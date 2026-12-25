package smtp

import "testing"

func FuzzExtractPath(f *testing.F) {
	f.Add("FROM:<a@example.com>", "FROM:")
	f.Add("TO:<> BODY=8BITMIME", "TO:")
	f.Fuzz(func(t *testing.T, arg, keyword string) {
		addr, ok := extractPath(arg, keyword)
		if ok && len(keyword) > 0 {
			_ = addr
		}
	})
}
