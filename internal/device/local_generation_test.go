package device

import "testing"

func TestParseLocalGenerationCompletion(t *testing.T) {
	for _, test := range []struct {
		name, runtime, response string
		complete                bool
	}{
		{"Ollama stop", RuntimeOllama, `{"response":"报告正文","done":true,"done_reason":"stop"}`, true},
		{"Ollama length", RuntimeOllama, `{"response":"报告正文","done":true,"done_reason":"length"}`, false},
		{"Ollama unfinished", RuntimeOllama, `{"response":"报告正文","done":false}`, false},
		{"MLX stop", RuntimeMLX, `{"choices":[{"message":{"content":"报告正文"},"finish_reason":"stop"}]}`, true},
		{"MLX length", RuntimeMLX, `{"choices":[{"message":{"content":"报告正文"},"finish_reason":"length"}]}`, false},
		{"MLX unknown completion", RuntimeMLX, `{"choices":[{"message":{"content":"报告正文"}}]}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text, unfinished, err := parseLocalGeneration(test.runtime, []byte(test.response))
			if err != nil || text != "报告正文" || (unfinished == "") != test.complete {
				t.Fatalf("unexpected generation result: text=%q unfinished=%q error=%v", text, unfinished, err)
			}
		})
	}
}
