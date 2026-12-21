package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"bluesoc/internal/fleet"
)

func TestEnrollmentFailureWithoutPrivateText(t *testing.T) {
	for input, want := range map[error]string{
		fmt.Errorf("private detail: %w", fleet.ErrUnavailable): "unavailable",
		errors.New("private detail"):                           "unclassified",
		fleet.ErrDenied:                                        "grant denied",
	} {
		if enrollmentFailure(input) != want {
			t.Errorf("expected category %s", want)
		}
	}
}

func TestGrantDiagnosticIsBounded(t *testing.T) {
	for data, want := range map[string]string{
		`{"code":"grant_audit_unavailable","error":"private detail"}`: "grant_audit_unavailable",
		`{"code":"registry_unavailable"}`:                             "registry_unavailable",
		`{"code":"grant_invalid"}`:                                    "grant_invalid",
		`{"code":"alias_conflict"}`:                                   "alias_conflict",
		`{"code":"unknown private text"}`:                             "unclassified",
		`{"code":"grant_invalid"}{}`:                                  "unclassified",
		`{"code":"grant_invalid"}` + strings.Repeat(" ", 1024):        "unclassified",
		`{"error":"no code"}`:                                         "unclassified",
	} {
		if grantFailureCode(strings.NewReader(data)) != want {
			t.Errorf("expected category %s", want)
		}
	}
}
