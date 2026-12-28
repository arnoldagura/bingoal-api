package handlers

import (
	"strings"
	"unicode"

	"github.com/gofiber/fiber/v2"
)

// refusedWords are slurs and sexually explicit words that other people should
// not be shown. Ordinary swearing is allowed, and words that are also names or
// everyday words are left out, to avoid refusing harmless goals.
var refusedWords = wordSet(`nigger nigga faggot fag tranny retard chink gook wetback
	paki raghead towelhead kikes spic beaner shemale whore slut cunt rapist rape
	blowjob handjob cumshot creampie gangbang bukkake deepthroat milf dildo porn
	porno pornhub hentai incest pedo pedophile paedophile childporn heil hitler kkk kys`)

func wordSet(list string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(list) {
		set[word] = true
	}
	return set
}

// lookalikes undoes common ways of hiding a word.
var lookalikes = strings.NewReplacer("4", "a", "@", "a", "3", "e", "1", "i", "!", "i", "0", "o", "5", "s", "$", "s", "7", "t")

// refused tells whether a text holds a refused word. It looks at whole words,
// so places and names that merely contain one are fine.
func refused(text string) bool {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("@!$", r)
	})
	for _, word := range words {
		word = strings.Trim(word, "@!$")
		// A 1 can stand for an i or an l
		for _, plain := range []string{lookalikes.Replace(word), lookalikes.Replace(strings.ReplaceAll(word, "1", "l"))} {
			if refusedWords[plain] || refusedWords[strings.TrimSuffix(plain, "s")] {
				return true
			}
		}
	}
	return false
}

// checkWords refuses a request when any of the texts holds a refused word.
func checkWords(texts ...*string) error {
	for _, text := range texts {
		if text != nil && refused(*text) {
			return fiber.NewError(fiber.StatusBadRequest, "That has a word that isn't allowed here. Please change it.")
		}
	}
	return nil
}
