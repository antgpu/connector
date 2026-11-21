package api

import (
	"errors"
	"net/http"
	"testing"
)

func TestMachineControlErrorOnlyTreatsExplicitEnrollmentRejectionAsTerminal(t *testing.T) {
	for _, body := range []string{
		`{"code":"enrollment_token_rejected"}`,
		`{"error_code":"enrollment_token_rejected"}`,
		`{"error":"Invalid or already used one-time token: token not found or already used."}`,
	} {
		if err := machineControlError(http.StatusForbidden, []byte(body)); !errors.Is(err, ErrEnrollmentTokenRejected) {
			t.Errorf("expected terminal rejection for %s, got %v", body, err)
		}
	}
	if err := machineControlError(http.StatusForbidden, []byte("access denied")); err != nil {
		t.Fatalf("ordinary 403 was interpreted as terminal removal: %v", err)
	}
}
