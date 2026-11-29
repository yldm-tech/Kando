//go:build !race

package main

// raceWaits makes wait longer under the race detector (helpers_test.go).
const raceWaits = 1
