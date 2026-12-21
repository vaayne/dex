package session

import (
	"encoding/json"
	"strconv"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

// AnswerApproval answers a pending runtime→app approval request.
func (s *Session) AnswerApproval(requestID string, decision contract.ApprovalDecision) contract.AnswerApprovalOutcome {
	s.mu.Lock()
	if !s.pendingApps[requestID] {
		s.mu.Unlock()
		return contract.AnswerApprovalOutcome{Kind: "rejected", RequestID: requestID, Code: "unknown_request", Reason: "No pending approval request with this id"}
	}
	delete(s.pendingApps, requestID)
	s.mu.Unlock()
	native := jsonx.Marshal(decision)
	outcome := s.AnswerApp(requestID, native)
	return contract.AnswerApprovalOutcome{Kind: "answered", RequestID: requestID, Seq: &outcome.Seq, Response: &outcome.Response}
}

// AnswerQuestion answers a pending runtime→app user question request.
func (s *Session) AnswerQuestion(requestID string, answer contract.UserQuestionAnswer) contract.AnswerQuestionOutcome {
	s.mu.Lock()
	if !s.pendingApps[requestID] {
		s.mu.Unlock()
		return contract.AnswerQuestionOutcome{Kind: "rejected", RequestID: requestID, Code: "unknown_request", Reason: "No pending question request with this id"}
	}
	delete(s.pendingApps, requestID)
	s.mu.Unlock()
	native := jsonx.Marshal(answer)
	outcome := s.AnswerApp(requestID, native)
	return contract.AnswerQuestionOutcome{Kind: "answered", RequestID: requestID, Seq: &outcome.Seq, Response: &outcome.Response}
}

// AppendAppRequest records a runtime→app request (approval, question, external tool).
func (s *Session) AppendAppRequest(requestType string, native json.RawMessage) contract.RequestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	env := s.envelopeLocked("")
	body := contract.RequestBody{Kind: "native", Type: requestType, Native: jsonx.Copy(native)}
	request := contract.RequestRecord{
		RecordEnvelope: env, Kind: contract.RecordKindRequest,
		ID: "app-" + strconv.FormatInt(env.Seq, 10), Direction: contract.RequestToApp, Body: body,
	}
	s.records = append(s.records, contract.RawEvent{RecordEnvelope: env, Kind: contract.RecordKindRequest, ID: request.ID, Direction: contract.RequestToApp, Body: jsonx.Marshal(body)})
	s.pendingApps[request.ID] = true
	s.emitLocked(env, contract.EventBody{Kind: "app_request", RequestID: request.ID, Type: requestType})
	return request
}
