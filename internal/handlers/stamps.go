package handlers

import (
	"regexp"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// A stamp is what a finished goal shows on its square, and a board can have one
// for all its goals. The apps draw it. It is a name, "emoji:" and one emoji, or
// "draw:" and the lines of someone's own drawing. Empty gives the usual look:
// the goal's photo, or the round ink stamp.
var namedStamps = []string{"photo", "ink", "star", "heart", "clover", "smiley", "tick", "cross", "date"}

const (
	maxStamp = 4000
	maxEmoji = 64 // bytes. The longest, a couple with two skin tones, has 35

	picture    = `[\p{So}\p{Sm}\x{1F000}-\x{1FBFF}\x{203C}\x{2049}\x{2139}\x{3030}\x{303D}]`
	variations = `[\x{FE0F}\x{1F3FB}-\x{1F3FF}\x{20E3}]*`
	// What can be part of a joined emoji. Not letters in circles or squares: joined, those spell words
	joinable = `[\x{2194}\x{2195}\x{2300}-\x{23FF}\x{2600}-\x{27BF}\x{2B00}-\x{2BFF}\x{1F300}-\x{1FAFF}]` + variations
)

var (
	// A flag, a keycap, the flag of a region such as Scotland, one picture, or several joined into one
	oneEmoji = regexp.MustCompile(`^(?:[\x{1F1E6}-\x{1F1FF}]{2}|[0-9#*]\x{FE0F}?\x{20E3}|` +
		`\x{1F3F4}[\x{E0030}-\x{E0039}\x{E0061}-\x{E007A}]{3,6}\x{E007F}|` +
		picture + variations + `|` + joinable + `(?:\x{200D}` + joinable + `)+)$`)
	// Points such as 12,200 with a space between them, and a semicolon between lines
	drawing = regexp.MustCompile(`^draw:\d{1,3},\d{1,3}(?:[ ;]\d{1,3},\d{1,3})*$`)
)

func isEmoji(text string) bool { return len(text) <= maxEmoji && oneEmoji.MatchString(text) }

// checkStamp refuses a stamp the apps can't draw. Drawings are only for personal
// boards: on a shared one other people would see them, and can't report them yet.
func checkStamp(stamp *string, boardType string) error {
	if stamp == nil || *stamp == "" || slices.Contains(namedStamps, *stamp) {
		return nil
	}
	if emoji, ok := strings.CutPrefix(*stamp, "emoji:"); ok && isEmoji(emoji) {
		return nil
	}
	if len(*stamp) > maxStamp || !drawing.MatchString(*stamp) {
		return fiber.NewError(fiber.StatusBadRequest, "This stamp can't be used. Please choose another one.")
	}
	if boardType == "shared" {
		return fiber.NewError(fiber.StatusBadRequest, "Drawings can't be used on shared boards.")
	}
	return nil
}

// checkIcon refuses anything but one emoji. The icon is shown to everyone on a
// shared board, so text would get around checkWords. What is saved already is fine.
func checkIcon(icon, saved *string) error {
	if icon == nil || *icon == "" || (saved != nil && *icon == *saved) || isEmoji(*icon) {
		return nil
	}
	return fiber.NewError(fiber.StatusBadRequest, "Please choose one emoji.")
}
