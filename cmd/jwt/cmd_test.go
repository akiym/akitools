package jwt

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestInspect(t *testing.T) {
	enc := base64.RawURLEncoding.EncodeToString
	token := enc([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." +
		enc([]byte(`{"sub":"<a>","iat":1700000000,"n":42,"big":12345678901234567890,"f":1700000000.5,"aud":["x",true,null],"o":{},"a":[]}`)) + ".sig\n"

	got, err := inspect(token, time.UTC, false)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "header": {
    "alg": "HS256",
    "typ": "JWT"
  },
  "payload": {
    "a": [],
    "aud": [
      "x",
      true,
      null
    ],
    "big": 12345678901234567890,
    "f": 1700000000.5,
    "iat": "[*] 2023-11-14T22:13:20+0000 (1700000000)",
    "n": 42,
    "o": {},
    "sub": "<a>"
  }
}
`
	if string(got) != want {
		t.Errorf("inspect() =\n%s\nwant\n%s", got, want)
	}
}

func TestInspectMalformed(t *testing.T) {
	for _, token := range []string{"", "a.b", "!!.e30.x", "e30.bm90anNvbg.x"} {
		if _, err := inspect(token, time.UTC, false); err == nil {
			t.Errorf("inspect(%q): expected an error", token)
		}
	}
}

func TestInspectColor(t *testing.T) {
	enc := base64.RawURLEncoding.EncodeToString
	token := enc([]byte(`{}`)) + "." + enc([]byte(`{"s":"v","n":null,"i":1}`)) + ".sig"

	got, err := inspect(token, time.UTC, true)
	if err != nil {
		t.Fatal(err)
	}
	const (
		k = "\x1b[34;1m"
		s = "\x1b[0;32m"
		n = "\x1b[1;30m"
		p = "\x1b[1;39m"
		r = "\x1b[0m"
	)
	want := p + "{" + r + "\n" +
		"  " + k + `"header"` + r + p + ":" + r + " " + p + "{}" + r + p + "," + r + "\n" +
		"  " + k + `"payload"` + r + p + ":" + r + " " + p + "{" + r + "\n" +
		"    " + k + `"i"` + r + p + ":" + r + " 1" + p + "," + r + "\n" +
		"    " + k + `"n"` + r + p + ":" + r + " " + n + "null" + r + p + "," + r + "\n" +
		"    " + k + `"s"` + r + p + ":" + r + " " + s + `"v"` + r + "\n" +
		"  " + p + "}" + r + "\n" +
		p + "}" + r + "\n"
	if string(got) != want {
		t.Errorf("inspect() = %q\nwant %q", got, want)
	}
}
