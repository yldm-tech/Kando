package everyapi

import (
	"errors"
	"os"
)

// ErrNoKey is there being no EveryAPI key to ask with: neither one entered nor a sign-in that gives one.
var ErrNoKey = errors.New("everyapi: no key to ask with")

// EnvKey reports whether key, the AI service's EveryAPI key, came from the environment rather than from the AI page: KANDO_LLM_API_KEY or EVERYAPI_API_KEY, which the settings never change.
func EnvKey(key string) bool {
	return key != "" && (key == os.Getenv("KANDO_LLM_API_KEY") || key == os.Getenv("EVERYAPI_API_KEY"))
}
