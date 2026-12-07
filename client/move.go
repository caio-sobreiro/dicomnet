package client

import (
	"fmt"

	"github.com/caio-sobreiro/dicomnet/dicom"
	"github.com/caio-sobreiro/dicomnet/dimse"
	"github.com/caio-sobreiro/dicomnet/types"
)

// CMoveRequest encapsulates the information required to perform a C-MOVE operation.
type CMoveRequest struct {
	SOPClassUID     string // default: Study Root Q/R - MOVE
	MessageID       uint16
	Priority        uint16
	MoveDestination string         // AE title the SCP must send the instances to
	Dataset         *dicom.Dataset // Query identifying which instances to move
}

// CMoveResponse represents a single C-MOVE response from the SCP.
type CMoveResponse struct {
	Status                         uint16
	MessageID                      uint16
	NumberOfRemainingSuboperations *uint16
	NumberOfCompletedSuboperations *uint16
	NumberOfFailedSuboperations    *uint16
	NumberOfWarningSuboperations   *uint16
}

// SendCMove asks the SCP to C-STORE the matching instances to MoveDestination,
// and blocks until the final C-MOVE-RSP. The instances arrive on separate
// associations, so the caller must run an SCP for the destination AE title.
//
// Some SCPs send no pending responses, so the association's ReadTimeout must
// cover the longest expected silence, up to the whole transfer.
func (a *Association) SendCMove(req *CMoveRequest) ([]*CMoveResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("c-move request cannot be nil")
	}
	if req.Dataset == nil {
		return nil, fmt.Errorf("c-move request requires a dataset")
	}
	if req.MoveDestination == "" {
		return nil, fmt.Errorf("c-move request requires a move destination")
	}

	sopClass := req.SOPClassUID
	if sopClass == "" {
		sopClass = types.StudyRootQueryRetrieveInformationModelMove
	}

	messageID := req.MessageID
	if messageID == 0 {
		messageID = 1
	}

	presContextID, err := a.GetPresentationContextID(sopClass)
	if err != nil {
		return nil, err
	}
	transferSyntax, err := a.GetNegotiatedTransferSyntax(sopClass)
	if err != nil {
		return nil, err
	}

	datasetBytes, err := dicom.EncodeDatasetWithTransferSyntax(req.Dataset, transferSyntax)
	if err != nil {
		return nil, fmt.Errorf("failed to encode C-MOVE identifier: %w", err)
	}

	commandData, err := dimse.EncodeCommand(&types.Message{
		CommandField:        dimse.CMoveRQ,
		MessageID:           messageID,
		Priority:            req.Priority,
		AffectedSOPClassUID: sopClass,
		MoveDestination:     req.MoveDestination,
		CommandDataSetType:  0x0000, // Dataset present
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode C-MOVE command: %w", err)
	}

	if err := dimse.SendDIMSEMessage(a.conn, presContextID, a.maxPDULength, commandData, datasetBytes); err != nil {
		return nil, fmt.Errorf("failed to send C-MOVE request: %w", err)
	}

	var responses []*CMoveResponse
	for {
		msg, _, err := dimse.ReceiveDIMSEMessage(a.conn)
		if err != nil {
			return responses, fmt.Errorf("failed to receive C-MOVE response: %w", err)
		}
		if msg.CommandField != dimse.CMoveRSP {
			return responses, fmt.Errorf("unexpected response command: 0x%04X (expected C-MOVE-RSP)", msg.CommandField)
		}

		responses = append(responses, &CMoveResponse{
			Status:                         msg.Status,
			MessageID:                      msg.MessageIDBeingRespondedTo,
			NumberOfRemainingSuboperations: msg.NumberOfRemainingSuboperations,
			NumberOfCompletedSuboperations: msg.NumberOfCompletedSuboperations,
			NumberOfFailedSuboperations:    msg.NumberOfFailedSuboperations,
			NumberOfWarningSuboperations:   msg.NumberOfWarningSuboperations,
		})

		// 0xFF00 and 0xFF01 are both pending.
		if msg.Status&0xFFFE != dimse.StatusPending {
			return responses, nil
		}
	}
}
