package oar

import (
	"encoding/json"
	"strconv"
)

// AnswerApproval answers a pending runtime→app approval request.
func (s *Session) AnswerApproval(requestID string, decision ApprovalDecision) AnswerApprovalOutcome {
	s.mu.Lock()
	if !s.pendingApps[requestID] {
		s.mu.Unlock()
		return AnswerApprovalOutcome{Kind: "rejected", RequestID: requestID, Code: "unknown_request", Reason: "No pending approval request with this id"}
	}
	delete(s.pendingApps, requestID)
	s.mu.Unlock()
	native := marshalRaw(decision)
	outcome := s.AnswerApp(requestID, native)
	return AnswerApprovalOutcome{Kind: "answered", RequestID: requestID, Seq: &outcome.Seq, Response: &outcome.Response}
}

// AnswerQuestion answers a pending runtime→app user question request.
func (s *Session) AnswerQuestion(requestID string, answer UserQuestionAnswer) AnswerQuestionOutcome {
	s.mu.Lock()
	if !s.pendingApps[requestID] {
		s.mu.Unlock()
		return AnswerQuestionOutcome{Kind: "rejected", RequestID: requestID, Code: "unknown_request", Reason: "No pending question request with this id"}
	}
	delete(s.pendingApps, requestID)
	s.mu.Unlock()
	native := marshalRaw(answer)
	outcome := s.AnswerApp(requestID, native)
	return AnswerQuestionOutcome{Kind: "answered", RequestID: requestID, Seq: &outcome.Seq, Response: &outcome.Response}
}

// AppendAppRequest records a runtime→app request (approval, question, external tool).
func (s *Session) AppendAppRequest(requestType string, native json.RawMessage) RequestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	env := s.envelopeLocked("")
	body := RequestBody{Kind: "native", Type: requestType, Native: rawCopy(native)}
	request := RequestRecord{
		RecordEnvelope: env, Kind: RecordKindRequest,
		ID: "app-" + strconv.FormatInt(env.Seq, 10), Direction: RequestToApp, Body: body,
	}
	s.records = append(s.records, RawEvent{RecordEnvelope: env, Kind: RecordKindRequest, ID: request.ID, Direction: RequestToApp, Body: marshalRaw(body)})
	s.pendingApps[request.ID] = true
	s.emitLocked(env, EventBody{Kind: "app_request", RequestID: request.ID, Type: requestType})
	return request
}
