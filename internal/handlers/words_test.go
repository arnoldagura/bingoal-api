package handlers

import "testing"

func TestRefused(t *testing.T) {
	for text, want := range map[string]bool{
		"":                             false,
		"Run a 5K in 2027":             false,
		"Visit Scunthorpe":             false,
		"Eat more grapes":              false,
		"Get my damn taxes done":       false,
		"Grow raspberries!":            false,
		"slut":                         true,
		"You SLUTS.":                   true,
		"s1ut":                         true,
		"what a wh0re!!":               true,
		"5 books, 455 pages, 7 films!": false,
	} {
		if got := refused(text); got != want {
			t.Errorf("refused(%q) = %v, want %v", text, got, want)
		}
	}
}
