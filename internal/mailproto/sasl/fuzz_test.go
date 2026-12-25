package sasl

import "testing"

func FuzzServerNext(f *testing.F) {
	f.Add([]byte("\x00user\x00pass"))
	f.Add([]byte("user digest"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, response []byte) {
		for _, s := range []Server{
			NewPlainServer(func(_, _, _ string) error { return nil }),
			NewLoginServer(func(_, _ string) error { return nil }),
			NewCramMD5Server(func(string) ([]byte, error) { return []byte("secret"), nil }),
			NewAnonymousServer(func(string) error { return nil }),
		} {
			for i := 0; i < 4; i++ {
				challenge, done, err := s.Next(response)
				_ = challenge
				if done || err != nil {
					break
				}
			}
		}
	})
}
