package issueproperty

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestMultiSelectValueLimit(t *testing.T) {
	options := make([]propertyOption, 200)
	ids := make([]string, len(options))
	for i := range options {
		ids[i] = uuid.NewString()
		options[i] = propertyOption{ID: ids[i], Name: fmt.Sprintf("Option %d", i)}
	}
	config, err := json.Marshal(propertyConfig{Options: options})
	if err != nil {
		t.Fatal(err)
	}
	def := db.IssueProperty{Type: "multi_select", Config: config}

	for _, count := range []int{1, 50, 51, 200} {
		t.Run(fmt.Sprintf("%d distinct values", count), func(t *testing.T) {
			values := slices.Clone(ids[len(ids)-count:])
			slices.Reverse(values)
			raw, _ := json.Marshal(values)
			stored, err := ValidateValue(def, raw)
			if count > 50 {
				if err == nil || !strings.Contains(err.Error(), "more than 50 options") {
					t.Fatalf("expected selection limit error, got %s, %v", stored, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(ids[len(ids)-count:])
			if string(stored) != string(want) {
				t.Fatalf("stored = %s, want config order %s", stored, want)
			}
		})
	}

	t.Run("duplicates retain existing canonicalization", func(t *testing.T) {
		values := slices.Repeat(ids[:50], 4)
		raw, _ := json.Marshal(values)
		stored, err := ValidateValue(def, raw)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := json.Marshal(ids[:50])
		if string(stored) != string(want) {
			t.Fatalf("stored = %s, want deduplicated %s", stored, want)
		}
	})
}

func TestSelectValueHintsAreBounded(t *testing.T) {
	for _, count := range []int{1, 20, 21, 200} {
		t.Run(fmt.Sprintf("%d options", count), func(t *testing.T) {
			options := make([]propertyOption, count)
			for i := range options {
				options[i] = propertyOption{ID: uuid.NewString(), Name: fmt.Sprintf("Option %d", i)}
			}
			config, _ := json.Marshal(propertyConfig{Options: options})
			for _, propertyType := range []string{"select", "multi_select"} {
				def := db.IssueProperty{Type: propertyType, Config: config}
				_, err := ValidateValue(def, json.RawMessage(`"unknown"`))
				if err == nil {
					t.Fatal("invalid selection accepted")
				}
				message := err.Error()
				for _, option := range options[:min(count, 20)] {
					if !strings.Contains(message, option.ID+" ("+option.Name+")") {
						t.Fatalf("%s error missing option %s: %s", propertyType, option.ID, message)
					}
				}
				if count > 20 {
					if strings.Contains(message, options[20].ID) || !strings.Contains(message, fmt.Sprintf("%d more options", count-20)) {
						t.Fatalf("%s error should truncate long lists: %s", propertyType, message)
					}
				}
				last := options[count-1].ID
				var value any = last
				if propertyType == "multi_select" {
					value = []string{last}
				}
				raw, _ := json.Marshal(value)
				if _, err := ValidateValue(def, raw); err != nil {
					t.Fatalf("%s rejected last valid option: %v", propertyType, err)
				}
			}
		})
	}
}

func TestValidateValueRejectsNULOnlyText(t *testing.T) {
	// JSON decoding turns \u0000 escapes into real NUL bytes. textItem has to
	// sanitize those bytes before it decides whether the value is empty.
	for _, propertyType := range []string{"text", "multi_text"} {
		def := db.IssueProperty{Type: propertyType}
		for _, sample := range []string{"\x00", "  \x00  ", "\x00\x00"} {
			var value any = sample
			if propertyType == "multi_text" {
				value = []string{sample}
			}
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := ValidateValue(def, raw)
			if err == nil {
				t.Fatalf("%s accepted %s as %s, want an empty-value error", propertyType, raw, stored)
			}
			if !strings.Contains(err.Error(), "cannot be empty") {
				t.Fatalf("%s rejected %s with %q, want an empty-value error", propertyType, raw, err)
			}
		}
	}

	// NULs mixed into real text are still stripped from the canonical value.
	def := db.IssueProperty{Type: "text"}
	raw, _ := json.Marshal("a\x00b")
	stored, err := ValidateValue(def, raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != "\"ab\"" {
		t.Fatalf("stored = %s, want \"ab\"", stored)
	}
}
