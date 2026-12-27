package identity

import "testing"

func TestOriginAndPassword(t *testing.T) {
	if _, err := ParseOrigin("http://example.org"); err == nil {
		t.Fatal("non-local HTTP accepted")
	}
	if _, err := ParseOrigin("http://127.0.0.1:8080"); err != nil {
		t.Fatal(err)
	}
	if ValidPassword("        ") || ValidPassword("七个字符不够长") || !ValidPassword("一二三四五六七八") {
		t.Fatal("unexpected password length policy")
	}
}
