package llm

import "testing"

func TestStripFence(t *testing.T) {
	cases := map[string]string{
		`{"a":1}`:                 `{"a":1}`,
		"```json\n{\"a\":1}\n```": `{"a":1}`,
		"<think>hmm, {not this}</think>\n{\"a\":1}":     `{"a":1}`,
		"<think>x</think>```json\n{\"a\":1}\n```":       `{"a":1}`,
		"Here is the answer:\n{\"a\":{\"b\":2}}\nDone.": `{"a":{"b":2}}`,
		"no json": "no json",
	}
	for in, want := range cases {
		if got := StripFence(in); got != want {
			t.Errorf("StripFence(%q) = %q, want %q", in, got, want)
		}
	}
}
