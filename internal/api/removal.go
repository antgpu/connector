package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

var ErrEnrollmentTokenRejected = errors.New("enrollment token was used or has expired")

type MachineRemovedError struct {
	Notice ConnectorRemoveInput
}

func (*MachineRemovedError) Error() string { return "machine removed from platform" }

func machineControlError(statusCode int, body []byte) error {
	var response struct {
		Code      string `json:"code"`
		ErrorCode string `json:"error_code"`
		MachineID string `json:"machine_id"`
		RemovalID string `json:"removal_id"`
	}
	_ = json.Unmarshal(body, &response)
	switch statusCode {
	case http.StatusGone:
		if response.Code == "machine_removed" {
			machineID, machineErr := uuid.Parse(response.MachineID)
			removalID, removalErr := uuid.Parse(response.RemovalID)
			if machineErr == nil && removalErr == nil {
				return &MachineRemovedError{Notice: ConnectorRemoveInput{
					MachineID: machineID.String(),
					RemovalID: removalID.String(),
					Reason:    "removed_from_platform",
				}}
			}
		}
	case http.StatusForbidden:
		// The previous backend returned the tunnel library's error in its message.
		message := strings.ToLower(string(body))
		if response.Code == "enrollment_token_rejected" ||
			response.ErrorCode == "enrollment_token_rejected" ||
			strings.Contains(message, "invalid or already used one-time token: token not found or already used") ||
			strings.Contains(message, "invalid or already used one-time token: token has expired") {
			return ErrEnrollmentTokenRejected
		}
	}
	return nil
}

func (s APIService) AcknowledgeRemoval(ctx context.Context, removalID string) error {
	id, err := uuid.Parse(removalID)
	if err != nil {
		return fmt.Errorf("invalid removal id: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.APIAddr+"/machines/removals/"+id.String()+"/ack", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.MachineAuthData.MachineToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("acknowledge machine removal: HTTP %d", resp.StatusCode)
	}
	return nil
}
