package client

import (
	"net"
	"testing"
	"time"

	"github.com/caio-sobreiro/dicomnet/dicom"
	"github.com/caio-sobreiro/dicomnet/dimse"
	"github.com/caio-sobreiro/dicomnet/types"
)

func TestSendCMove(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	sopClass := types.StudyRootQueryRetrieveInformationModelMove
	assoc := &Association{
		conn:         &timeoutConn{Conn: clientConn, readTimeout: time.Second, writeTimeout: time.Second},
		maxPDULength: 16384,
		presentationCtxs: map[byte]*PresentationContext{
			1: {ID: 1, AbstractSyntax: sopClass, TransferSyntax: types.ImplicitVRLittleEndian, Accepted: true},
		},
	}

	requests := make(chan *types.Message, 1)
	go func() {
		msg, _, err := dimse.ReceiveDIMSEMessage(serverConn)
		if err != nil {
			close(requests)
			return
		}
		requests <- msg
		completed := uint16(2)
		for _, status := range []uint16{dimse.StatusPending, dimse.StatusSuccess} {
			command, _ := dimse.EncodeCommand(&types.Message{
				CommandField:                   dimse.CMoveRSP,
				MessageIDBeingRespondedTo:      msg.MessageID,
				CommandDataSetType:             0x0101,
				Status:                         status,
				NumberOfCompletedSuboperations: &completed,
			})
			if dimse.SendDIMSEMessage(serverConn, 1, 16384, command, nil) != nil {
				return
			}
		}
	}()

	dataset := dicom.NewDataset()
	dataset.AddElement(dicom.Tag{Group: 0x0020, Element: 0x000D}, dicom.VR_UI, "1.2.3")

	responses, err := assoc.SendCMove(&CMoveRequest{MoveDestination: "DEST", Dataset: dataset})
	if err != nil {
		t.Fatalf("SendCMove: %v", err)
	}
	request := <-requests
	if request.CommandField != dimse.CMoveRQ || request.MoveDestination != "DEST" {
		t.Errorf("unexpected request: %+v", request)
	}
	if len(responses) != 2 || responses[1].Status != dimse.StatusSuccess {
		t.Fatalf("unexpected responses: %+v", responses)
	}
	if got := responses[1].NumberOfCompletedSuboperations; got == nil || *got != 2 {
		t.Errorf("completed = %v, want 2", got)
	}
}

func TestSendCMoveRequiresDestination(t *testing.T) {
	assoc := &Association{}
	if _, err := assoc.SendCMove(&CMoveRequest{Dataset: dicom.NewDataset()}); err == nil {
		t.Fatal("expected an error")
	}
}
