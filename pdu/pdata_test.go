package pdu

import (
	"encoding/binary"
	"testing"
)

type recordingHandler struct{ headers []byte }

func (h *recordingHandler) HandleDIMSEMessage(_ byte, header byte, _ []byte, _ *Layer) error {
	h.headers = append(h.headers, header)
	return nil
}

func TestHandlePDataTFProcessesEveryPDV(t *testing.T) {
	var data []byte
	for _, header := range []byte{0x03, 0x02} { // command, then dataset
		data = binary.BigEndian.AppendUint32(data, 4)
		data = append(data, 1, header, 0xAA, 0xBB)
	}

	handler := &recordingHandler{}
	layer := NewLayer(nil, handler, "TEST", nil)
	if err := layer.handlePDataTF(&PDU{Type: TypePDataTF, Data: data}); err != nil {
		t.Fatal(err)
	}
	if string(handler.headers) != "\x03\x02" {
		t.Errorf("headers = %v, want [3 2]", handler.headers)
	}
}
