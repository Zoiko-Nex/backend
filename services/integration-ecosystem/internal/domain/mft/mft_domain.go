package mft

import (
	"errors"
	"strings"
	"time"
)

var (
	ErrDecompressionBombDetected = errors.New("mft: decompression bomb detected (exceeds safe compression ratio)")
	ErrXXEForbidden              = errors.New("mft: XML external entity (XXE) expansion forbidden")
	ErrFileTooLarge              = errors.New("mft: file size exceeds profile maximum limit")
)

type FileTransferStatus string

const (
	StatusDetected          FileTransferStatus = "DETECTED"
	StatusReceived          FileTransferStatus = "RECEIVED"
	StatusIntegrityVerified FileTransferStatus = "INTEGRITY_VERIFIED"
	StatusDecryptedScanned  FileTransferStatus = "DECRYPTED_SCANNED"
	StatusSchemaValidated   FileTransferStatus = "SCHEMA_VALIDATED"
	StatusProcessing        FileTransferStatus = "PROCESSING"
	StatusProcessed         FileTransferStatus = "PROCESSED"
	StatusAcknowledged      FileTransferStatus = "ACKNOWLEDGED"
	StatusRejected          FileTransferStatus = "REJECTED"
	StatusQuarantined       FileTransferStatus = "QUARANTINED"
)

type FileProfile struct {
	ProfileID           string    `json:"profile_id"`
	TenantID            string    `json:"tenant_id"`
	PartnerID           string    `json:"partner_id,omitempty"`
	DatasetName         string    `json:"dataset_name"`
	ScopeType           string    `json:"scope_type"`
	FilePattern         string    `json:"file_pattern"`
	Format              string    `json:"format"`
	IsEncrypted         bool      `json:"is_encrypted"`
	EncryptionAlgorithm string    `json:"encryption_algorithm"`
	TenantResolverField string    `json:"tenant_resolver_field,omitempty"`
	MaxSizeBytes        int64     `json:"max_size_bytes"`
	CreatedAt           time.Time `json:"created_at"`
}

type FileTransfer struct {
	TransferID     string             `json:"transfer_id"`
	ProfileID      string             `json:"profile_id"`
	TenantID       string             `json:"tenant_id"`
	FileName       string             `json:"file_name"`
	FileSize       int64              `json:"file_size_bytes"`
	SHA256Checksum string             `json:"sha256_checksum"`
	Status         FileTransferStatus `json:"status"`
	RecordCount    int                `json:"record_count"`
	ProcessedCount int                `json:"processed_count"`
	ErrorCount     int                `json:"error_count"`
	StartedAt      *time.Time         `json:"started_at,omitempty"`
	CompletedAt    *time.Time         `json:"completed_at,omitempty"`
	ErrorSummary   string             `json:"error_summary,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
}

// SanitizeCSVCell prevents CSV Spreadsheet Formula Injection by escaping leading formula triggers.
// Triggers: '=', '+', '-', '@', '\t', '\r'
func SanitizeCSVCell(cell string) string {
	trimmed := strings.TrimSpace(cell)
	if len(trimmed) == 0 {
		return cell
	}

	firstChar := trimmed[0]
	if firstChar == '=' || firstChar == '+' || firstChar == '-' || firstChar == '@' || firstChar == '\t' || firstChar == '\r' {
		return "'" + cell
	}
	return cell
}

// CheckXXEProtection checks whether an XML payload contains DOCTYPE or ENTITY definitions (XXE protection §19.4).
func CheckXXEProtection(xmlPayload string) error {
	upper := strings.ToUpper(xmlPayload)
	if strings.Contains(upper, "<!DOCTYPE") || strings.Contains(upper, "<!ENTITY") {
		return ErrXXEForbidden
	}
	return nil
}

// CheckDecompressionRatio enforces max compression expansion ratio (100x default safety ceiling §19.4).
func CheckDecompressionRatio(compressedSize, uncompressedSize int64, maxRatio int64) error {
	if compressedSize <= 0 {
		return nil
	}
	if maxRatio <= 0 {
		maxRatio = 100 // Default 100:1 max ratio limit
	}
	if (uncompressedSize / compressedSize) > maxRatio {
		return ErrDecompressionBombDetected
	}
	return nil
}
