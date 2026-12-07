package client

import (
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/caio-sobreiro/dicomnet/pdu"
	"github.com/caio-sobreiro/dicomnet/types"
)

// Association represents a client-side DICOM association
type Association struct {
	conn                      net.Conn
	callingAETitle            string
	calledAETitle             string
	maxPDULength              uint32
	presentationCtxs          map[byte]*PresentationContext
	logger                    *slog.Logger
	preferredTransferSyntaxes []string
	sopClasses                []string
}

// PresentationContext holds negotiated presentation context info
type PresentationContext struct {
	ID             byte
	AbstractSyntax string
	TransferSyntax string
	Accepted       bool
}

// Config holds client configuration
type Config struct {
	CallingAETitle            string
	CalledAETitle             string
	MaxPDULength              uint32
	ConnectTimeout            time.Duration // Timeout for establishing connection (default: 30s)
	ReadTimeout               time.Duration // Timeout for read operations (default: 60s)
	WriteTimeout              time.Duration // Timeout for write operations (default: 60s)
	Logger                    *slog.Logger  // Logger for the association (default: slog.Default())
	PreferredTransferSyntaxes []string      // Transfer syntaxes to propose (default: Explicit VR, Implicit VR)
	SOPClasses                []string      // SOP Classes to propose (default: common storage + query/retrieve classes)
}

// Connect establishes a DICOM association with a remote SCP
func Connect(address string, config Config) (*Association, error) {
	if config.MaxPDULength == 0 {
		config.MaxPDULength = 16384 // Default 16KB
	}
	if config.ConnectTimeout == 0 {
		config.ConnectTimeout = 30 * time.Second
	}
	if config.ReadTimeout == 0 {
		config.ReadTimeout = 60 * time.Second
	}
	if config.WriteTimeout == 0 {
		config.WriteTimeout = 60 * time.Second
	}

	// Establish TCP connection with timeout
	dialer := &net.Dialer{
		Timeout: config.ConnectTimeout,
	}
	conn, err := dialer.Dial("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("failed to connect: %w", err)
	}

	// Apply the timeouts to each operation rather than to the whole association.
	conn = &timeoutConn{Conn: conn, readTimeout: config.ReadTimeout, writeTimeout: config.WriteTimeout}

	// Set logger
	logger := config.Logger
	if logger == nil {
		logger = slog.Default()
	}

	// Set default transfer syntaxes if not provided
	transferSyntaxes := config.PreferredTransferSyntaxes
	if len(transferSyntaxes) == 0 {
		transferSyntaxes = []string{
			types.ExplicitVRLittleEndian, // Explicit VR Little Endian (default)
			types.ImplicitVRLittleEndian, // Implicit VR Little Endian
		}
	}

	// Set default SOP classes if not provided
	sopClasses := config.SOPClasses
	if len(sopClasses) == 0 {
		sopClasses = getDefaultSOPClasses()
	}

	assoc := &Association{
		conn:                      conn,
		callingAETitle:            config.CallingAETitle,
		calledAETitle:             config.CalledAETitle,
		maxPDULength:              config.MaxPDULength,
		presentationCtxs:          make(map[byte]*PresentationContext),
		logger:                    logger,
		preferredTransferSyntaxes: transferSyntaxes,
		sopClasses:                sopClasses,
	}

	// Send association request
	if err := assoc.sendAssociateRQ(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to send A-ASSOCIATE-RQ: %w", err)
	}

	// Wait for association accept
	if err := assoc.receiveAssociateAC(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to receive A-ASSOCIATE-AC: %w", err)
	}

	logger.Info("DICOM association established",
		"remote_addr", address,
		"calling_ae", config.CallingAETitle,
		"called_ae", config.CalledAETitle)

	return assoc, nil
}

// Close gracefully closes the association
func (a *Association) Close() error {
	// Send release request
	if err := a.sendReleaseRQ(); err != nil {
		a.logger.Warn("Failed to send release request", "error", err)
	}

	// Wait for release response (with timeout handled by TCP)
	a.receiveReleaseRP()

	return a.conn.Close()
}

// getDefaultSOPClasses returns a default list of commonly used SOP Classes
func getDefaultSOPClasses() []string {
	return []string{
		// Verification
		types.VerificationSOPClass, // Verification SOP Class (C-ECHO)

		// Common Storage SOP Classes
		types.ComputedRadiographyImageStorage, // Computed Radiography
		types.CTImageStorage,                  // CT Image Storage
		types.EnhancedCTImageStorage,          // Enhanced CT
		types.MRImageStorage,                  // MR Image Storage
		types.EnhancedMRImageStorage,          // Enhanced MR
		types.UltrasoundImageStorage,          // Ultrasound Image Storage
		types.SecondaryCaptureImageStorage,    // Secondary Capture
		types.NuclearMedicineImageStorage,     // Nuclear Medicine
		types.PETImageStorage,                 // PET Image Storage
		types.EnhancedPETImageStorage,         // Enhanced PET

		// Digital Radiography
		types.DigitalXRayImageStorageForPresentation,            // Digital X-Ray Presentation
		types.DigitalXRayImageStorageForProcessing,              // Digital X-Ray Processing
		types.DigitalMammographyXRayImageStorageForPresentation, // Digital Mammography Presentation
		types.DigitalMammographyXRayImageStorageForProcessing,   // Digital Mammography Processing

		// X-Ray Angiographic
		types.XRayAngiographicImageStorage,      // X-Ray Angiographic
		types.EnhancedXAImageStorage,            // Enhanced XA
		types.XRayRadiofluoroscopicImageStorage, // X-Ray Radiofluoroscopic
		types.EnhancedXRFImageStorage,           // Enhanced XRF

		// RT (Radiation Therapy)
		types.RTImageStorage,        // RT Image
		types.RTDoseStorage,         // RT Dose
		types.RTStructureSetStorage, // RT Structure Set
		types.RTPlanStorage,         // RT Plan

		// Query/Retrieve - Study Root
		types.StudyRootQueryRetrieveInformationModelFind, // Study Root FIND
		types.StudyRootQueryRetrieveInformationModelMove, // Study Root MOVE
		types.StudyRootQueryRetrieveInformationModelGet,  // Study Root GET

		// Query/Retrieve - Patient Root
		types.PatientRootQueryRetrieveInformationModelFind, // Patient Root FIND
		types.PatientRootQueryRetrieveInformationModelMove, // Patient Root MOVE
		types.PatientRootQueryRetrieveInformationModelGet,  // Patient Root GET

		// Worklist
		types.ModalityWorklistInformationModelFind, // Modality Worklist FIND
	}
}

// sendAssociateRQ sends an A-ASSOCIATE-RQ PDU
func (a *Association) sendAssociateRQ() error {
	// Build A-ASSOCIATE-RQ PDU
	buf := make([]byte, 0, 4096)

	// Protocol version (2 bytes) = 0x0001
	buf = append(buf, 0x00, 0x01)

	// Reserved (2 bytes)
	buf = append(buf, 0x00, 0x00)

	// Called AE Title (16 bytes, space-padded)
	calledAE := make([]byte, 16)
	copy(calledAE, a.calledAETitle)
	for i := len(a.calledAETitle); i < 16; i++ {
		calledAE[i] = ' '
	}
	buf = append(buf, calledAE...)

	// Calling AE Title (16 bytes, space-padded)
	callingAE := make([]byte, 16)
	copy(callingAE, a.callingAETitle)
	for i := len(a.callingAETitle); i < 16; i++ {
		callingAE[i] = ' '
	}
	buf = append(buf, callingAE...)

	// Reserved (32 bytes)
	buf = append(buf, make([]byte, 32)...)

	// Application Context Item
	buf = append(buf, 0x10)                                   // Item type
	buf = append(buf, 0x00)                                   // Reserved
	buf = append(buf, 0x00, 0x15)                             // Length
	buf = append(buf, []byte(types.ApplicationContextUID)...) // Application Context UID

	// Add Presentation Contexts for all SOP Classes
	contextID := byte(1)
	for _, sopClass := range a.sopClasses {
		buf = a.addPresentationContext(buf, contextID, sopClass)
		contextID += 2 // Presentation context IDs must be odd
	}

	a.logger.Debug("Proposing presentation contexts",
		"count", len(a.sopClasses),
		"sop_classes", a.sopClasses)

	// User Information Item
	buf = a.addUserInformation(buf)

	// Write PDU header
	pduHeader := make([]byte, 6)
	pduHeader[0] = pdu.TypeAssociateRQ
	pduHeader[1] = 0x00 // Reserved
	binary.BigEndian.PutUint32(pduHeader[2:6], uint32(len(buf)))

	// Send PDU
	if _, err := a.conn.Write(pduHeader); err != nil {
		return err
	}
	if _, err := a.conn.Write(buf); err != nil {
		return err
	}

	return nil
}

// addPresentationContext adds a presentation context to the buffer
func (a *Association) addPresentationContext(buf []byte, contextID byte, abstractSyntax string) []byte {
	pcStart := len(buf)

	// Presentation Context Item
	buf = append(buf, 0x20)             // Item type
	buf = append(buf, 0x00)             // Reserved
	buf = append(buf, 0x00, 0x00)       // Length placeholder
	buf = append(buf, contextID)        // Presentation context ID
	buf = append(buf, 0x00, 0x00, 0x00) // Reserved

	// Abstract Syntax Sub-Item
	buf = append(buf, 0x30)                            // Item type
	buf = append(buf, 0x00)                            // Reserved
	buf = append(buf, 0x00, byte(len(abstractSyntax))) // Length
	buf = append(buf, []byte(abstractSyntax)...)

	// Transfer Syntax Sub-Items - use configured transfer syntaxes (order matters - first is preferred)
	for _, ts := range a.preferredTransferSyntaxes {
		buf = append(buf, 0x40)                // Item type
		buf = append(buf, 0x00)                // Reserved
		buf = append(buf, 0x00, byte(len(ts))) // Length
		buf = append(buf, []byte(ts)...)
	}

	// Update Presentation Context length
	pcLength := len(buf) - pcStart - 4
	binary.BigEndian.PutUint16(buf[pcStart+2:pcStart+4], uint16(pcLength))

	// Store presentation context for later use (with first transfer syntax as default)
	a.presentationCtxs[contextID] = &PresentationContext{
		ID:             contextID,
		AbstractSyntax: abstractSyntax,
		TransferSyntax: "",
		Accepted:       false,
	}

	return buf
}

// addUserInformation adds user information to the buffer
func (a *Association) addUserInformation(buf []byte) []byte {
	uiStart := len(buf)

	// User Information Item
	buf = append(buf, 0x50)       // Item type
	buf = append(buf, 0x00)       // Reserved
	buf = append(buf, 0x00, 0x00) // Length placeholder

	// Maximum Length Sub-Item
	buf = append(buf, 0x51)       // Item type
	buf = append(buf, 0x00)       // Reserved
	buf = append(buf, 0x00, 0x04) // Length
	maxLengthBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(maxLengthBytes, a.maxPDULength)
	buf = append(buf, maxLengthBytes...)

	// Implementation Class UID Sub-Item
	implClassUID := types.ImplementationClassUID
	buf = append(buf, 0x52)                          // Item type
	buf = append(buf, 0x00)                          // Reserved
	buf = append(buf, 0x00, byte(len(implClassUID))) // Length
	buf = append(buf, []byte(implClassUID)...)

	// Implementation Version Name Sub-Item
	implVersion := types.ImplementationVersionName
	buf = append(buf, 0x55)                         // Item type
	buf = append(buf, 0x00)                         // Reserved
	buf = append(buf, 0x00, byte(len(implVersion))) // Length
	buf = append(buf, []byte(implVersion)...)

	// Update User Information length
	uiLength := len(buf) - uiStart - 4
	binary.BigEndian.PutUint16(buf[uiStart+2:uiStart+4], uint16(uiLength))

	return buf
}

// receiveAssociateAC receives and parses A-ASSOCIATE-AC
func (a *Association) receiveAssociateAC() error {
	// Read PDU header
	header := make([]byte, 6)
	if _, err := io.ReadFull(a.conn, header); err != nil {
		return fmt.Errorf("failed to read PDU header: %w", err)
	}

	pduType := header[0]
	pduLength := binary.BigEndian.Uint32(header[2:6])

	if pduType == pdu.TypeAssociateRJ {
		return fmt.Errorf("association rejected by peer")
	}

	if pduType != pdu.TypeAssociateAC {
		return fmt.Errorf("unexpected PDU type: 0x%02x (expected A-ASSOCIATE-AC)", pduType)
	}

	// Read PDU data
	data := make([]byte, pduLength)
	if _, err := io.ReadFull(a.conn, data); err != nil {
		return fmt.Errorf("failed to read PDU data: %w", err)
	}

	// Parse variable items: presentation context results (0x21) and the
	// User Information item (0x50).
	offset := 68 // Skip fixed fields and app context
	for offset+4 <= len(data) {
		itemType := data[offset]
		itemLength := binary.BigEndian.Uint16(data[offset+2 : offset+4])
		itemEnd := offset + 4 + int(itemLength)
		if itemEnd > len(data) {
			break
		}

		switch itemType {
		case 0x21: // Presentation Context Item (A-ASSOCIATE-AC)
			a.parseACPresentationContext(data, offset, itemLength, itemEnd)
		case 0x50: // User Information Item
			peerMax, err := pdu.ParseUserInformation(data[offset+4 : itemEnd])
			if err != nil {
				a.logger.Warn("Failed to parse user information from A-ASSOCIATE-AC", "error", err)
			} else if peerMax > 0 && peerMax < a.maxPDULength {
				// peerMax == 0 means "unlimited" -> keep configured value.
				a.logger.Debug("Reducing max PDU length to peer's announced value",
					"configured", a.maxPDULength,
					"peer", peerMax)
				a.maxPDULength = peerMax
			}
		}

		offset = itemEnd
	}

	return nil
}

// parseACPresentationContext parses a single 0x21 Presentation Context Item from
// an A-ASSOCIATE-AC PDU and updates the matching proposed context.
//
// Per DICOM PS3.8 Table 9-18, the bytes after the 4-byte item header are:
// byte0 = presentation context ID, byte1 = reserved, byte2 = Result/Reason,
// byte3 = reserved, followed by a Transfer Syntax sub-item.
func (a *Association) parseACPresentationContext(data []byte, offset int, itemLength uint16, itemEnd int) {
	contextID := data[offset+4]
	result := byte(0xff)
	if itemLength >= 4 {
		result = data[offset+6]
	}
	accepted := result == 0

	transferSyntax := ""
	subOffset := offset + 8
	for subOffset+4 <= itemEnd {
		subItemType := data[subOffset]
		subItemLength := binary.BigEndian.Uint16(data[subOffset+2 : subOffset+4])
		subItemEnd := subOffset + 4 + int(subItemLength)
		if subItemEnd > itemEnd {
			break
		}

		if subItemType == 0x40 && subItemLength > 0 {
			tsVal := string(data[subOffset+4 : subItemEnd])
			transferSyntax = strings.TrimRight(tsVal, "\x00 ")
		}

		subOffset = subItemEnd
	}

	pc, ok := a.presentationCtxs[contextID]
	if !ok {
		return
	}

	pc.Accepted = accepted
	if accepted {
		if transferSyntax != "" {
			pc.TransferSyntax = transferSyntax
		}
		a.logger.Debug("Presentation context accepted",
			"context_id", contextID,
			"abstract_syntax", pc.AbstractSyntax,
			"transfer_syntax", pc.TransferSyntax)
		return
	}

	// Rejected contexts: a rejected AC context may still carry a meaningless
	// transfer syntax sub-item — ignore it and leave TransferSyntax empty so
	// the SCU never sends data on a context the SCP did not accept.
	pc.TransferSyntax = ""
	a.logger.Warn("Presentation context rejected by SCP",
		"context_id", contextID,
		"abstract_syntax", pc.AbstractSyntax,
		"reason", result)
}

// sendReleaseRQ sends an A-RELEASE-RQ PDU
func (a *Association) sendReleaseRQ() error {
	pduData := make([]byte, 6)
	pduData[0] = pdu.TypeReleaseRQ
	pduData[1] = 0x00
	binary.BigEndian.PutUint32(pduData[2:6], 4) // Length is always 4
	reserved := make([]byte, 4)

	if _, err := a.conn.Write(pduData); err != nil {
		return err
	}
	if _, err := a.conn.Write(reserved); err != nil {
		return err
	}

	return nil
}

// receiveReleaseRP receives A-RELEASE-RP (or timeout)
func (a *Association) receiveReleaseRP() error {
	header := make([]byte, 6)
	if _, err := io.ReadFull(a.conn, header); err != nil {
		return err // Connection closed or timeout
	}

	pduType := header[0]
	pduLength := binary.BigEndian.Uint32(header[2:6])

	if pduType != pdu.TypeReleaseRP {
		return fmt.Errorf("unexpected PDU type: 0x%02x", pduType)
	}

	// Read and discard PDU data
	data := make([]byte, pduLength)
	io.ReadFull(a.conn, data)

	return nil
}

// GetPresentationContextID finds a presentation context for the given abstract syntax
func (a *Association) GetPresentationContextID(abstractSyntax string) (byte, error) {
	for _, pc := range a.presentationCtxs {
		if pc.AbstractSyntax == abstractSyntax && pc.Accepted {
			return pc.ID, nil
		}
	}
	return 0, fmt.Errorf("no accepted presentation context for abstract syntax: %s", abstractSyntax)
}

// GetNegotiatedTransferSyntax returns the transfer syntax that was negotiated
// for the given SOP class (abstract syntax)
func (a *Association) GetNegotiatedTransferSyntax(abstractSyntax string) (string, error) {
	for _, pc := range a.presentationCtxs {
		if pc.AbstractSyntax == abstractSyntax && pc.Accepted {
			return pc.TransferSyntax, nil
		}
	}
	return "", fmt.Errorf("no accepted presentation context for abstract syntax: %s", abstractSyntax)
}
