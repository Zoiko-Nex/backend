package pb

import (
	"google.golang.org/protobuf/types/known/timestamppb"
)

type PaginationRequest struct {
	PageSize    int32  `protobuf:"varint,1,opt,name=page_size,json=pageSize,proto3" json:"page_size,omitempty"`
	CursorToken string `protobuf:"bytes,2,opt,name=cursor_token,json=cursorToken,proto3" json:"cursor_token,omitempty"`
}

type PaginationResponse struct {
	NextPageToken string `protobuf:"bytes,1,opt,name=next_page_token,json=nextPageToken,proto3" json:"next_page_token,omitempty"`
}

type ValidationFailureDetail struct {
	Violations []*ValidationFailureDetail_FieldViolation `protobuf:"bytes,1,rep,name=violations,proto3" json:"violations,omitempty"`
}

type ValidationFailureDetail_FieldViolation struct {
	Field  string `protobuf:"bytes,1,opt,name=field,proto3" json:"field,omitempty"`
	Reason string `protobuf:"bytes,2,opt,name=reason,proto3" json:"reason,omitempty"`
}

type MFAChallengeRequired struct {
	StepUpToken string `protobuf:"bytes,1,opt,name=step_up_token,json=stepUpToken,proto3" json:"step_up_token,omitempty"`
	MfaType     string `protobuf:"bytes,2,opt,name=mfa_type,json=mfaType,proto3" json:"mfa_type,omitempty"`
	Message     string `protobuf:"bytes,3,opt,name=message,proto3" json:"message,omitempty"`
}

type ResourceLockedDetail struct {
	ResourceUrn string                 `protobuf:"bytes,1,opt,name=resource_urn,json=resourceUrn,proto3" json:"resource_urn,omitempty"`
	LockedUntil *timestamppb.Timestamp `protobuf:"bytes,2,opt,name=locked_until,json=lockedUntil,proto3" json:"locked_until,omitempty"`
	Reason      string                 `protobuf:"bytes,3,opt,name=reason,proto3" json:"reason,omitempty"`
}
