package everyapi

import "testing"

// EnvKey tells a key from KANDO_LLM_API_KEY or EVERYAPI_API_KEY from one typed on the AI page; no key is none.
func TestEnvKey(t *testing.T) {
	t.Setenv("KANDO_LLM_API_KEY", "")
	t.Setenv("EVERYAPI_API_KEY", "sk-env-0123456789")
	if !EnvKey("sk-env-0123456789") || EnvKey("sk-typed-0123456789") || EnvKey("") {
		t.Fatal("EVERYAPI_API_KEY")
	}
	t.Setenv("KANDO_LLM_API_KEY", "sk-llm-0123456789")
	if !EnvKey("sk-llm-0123456789") {
		t.Fatal("KANDO_LLM_API_KEY")
	}
}
