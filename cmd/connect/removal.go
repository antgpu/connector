package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"

	"github.com/antgpu/connector/internal/api"
)

const removalMarkerPath = MachineAuthPath + ".removal.json"

func readRemovalMarker() (*api.ConnectorRemoveInput, error) {
	data, err := os.ReadFile(removalMarkerPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var notice api.ConnectorRemoveInput
	if err := json.Unmarshal(data, &notice); err != nil {
		return nil, err
	}
	return &notice, nil
}

func writeRemovalMarker(notice api.ConnectorRemoveInput) error {
	file, err := os.CreateTemp(".", ".connector-removal-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(notice)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return publishRemovalMarker(file.Name())
}

func acknowledgeConnectorRemoval(s api.APIService, removalID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	for attempt := 0; ; attempt++ {
		requestCtx, cancelRequest := context.WithTimeout(ctx, 2*time.Second)
		err := s.AcknowledgeRemoval(requestCtx, removalID)
		cancelRequest()
		if err == nil || attempt == 2 {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func finishConnectorRemoval(opts runtimeOptions, s api.APIService, notice api.ConnectorRemoveInput) {
	log.Printf("connector remove: machine_id=%s reason=%s", notice.MachineID, notice.Reason)
	if err := writeRemovalMarker(notice); err != nil {
		log.Printf("connector remove: save removal marker: %v", err)
	} else if notice.RemovalID != "" {
		if err := acknowledgeConnectorRemoval(s, notice.RemovalID); err != nil {
			log.Printf("connector remove: acknowledge removal: %v", err)
		}
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	stopped, err := s.DockerService.StopAllManagedContainers(stopCtx, 20*time.Second)
	if err != nil {
		log.Printf("connector remove: stop managed containers warning: %v", err)
	} else {
		log.Printf("connector remove: stopped %d managed containers", len(stopped.Stopped))
		for _, warning := range stopped.Warnings {
			log.Printf("connector remove: stop managed container warning: %s", warning)
		}
	}
	if err := cleanupConnectorLocalState(opts); err != nil {
		log.Printf("connector remove: cleanup warning: %v", err)
	}
}
