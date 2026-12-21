package document

import "github.com/asciimoo/nogon/server/languages"

const UnknownLanguage = languages.Unknown

// UnsupportedLanguages returns the configured tags without a detection model.
func UnsupportedLanguages(codes []string) []string {
	_, unsupported := languages.NormalizeCandidates(codes)
	return unsupported
}

// LanguageDetector detects the language of a text.
type LanguageDetector interface {
	DetectLanguage(string) string
}

// EvidenceLanguageDetector exposes the evidence behind a language decision.
// Detectors implementing only LanguageDetector remain supported.
type EvidenceLanguageDetector interface {
	LanguageDetector
	DetectLanguageWithEvidence(string) languages.Detection
}

type nullLangDetector struct{}

func NewNullLanguageDetector() LanguageDetector {
	return &nullLangDetector{}
}

func (d *nullLangDetector) DetectLanguage(s string) string {
	return UnknownLanguage
}

func (d *nullLangDetector) DetectLanguageWithEvidence(string) languages.Detection {
	return languages.Detection{Language: UnknownLanguage, Reason: languages.ReasonDisabled}
}
