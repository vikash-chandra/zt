package main

import "testing"

func TestExtractRequestToken(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		prefix string
		want   string
	}{
		{
			name:  "Full Zerodha Redirect URL",
			input: "http://127.0.0.1:8080/callback?status=success&request_token=d2nrICByntsQdwsxkdXwul7Ro6XyKXRk&action=login&type=login",
			want:  "d2nrICByntsQdwsxkdXwul7Ro6XyKXRk",
		},
		{
			name:  "Query String Only",
			input: "?status=success&request_token=abc1234567890xyzABCDEF1234567890&action=login",
			want:  "abc1234567890xyzABCDEF1234567890",
		},
		{
			name:  "Raw 32-char Token",
			input: "d2nrICByntsQdwsxkdXwul7Ro6XyKXRk",
			want:  "d2nrICByntsQdwsxkdXwul7Ro6XyKXRk",
		},
		{
			name:  "Legacy vj:vridhi prefix",
			input: "vj:vridhi:d2nrICByntsQdwsxkdXwul7Ro6XyKXRk",
			want:  "d2nrICByntsQdwsxkdXwul7Ro6XyKXRk",
		},
		{
			name:  "Empty input",
			input: "   ",
			want:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractRequestToken(tc.input, tc.prefix); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
