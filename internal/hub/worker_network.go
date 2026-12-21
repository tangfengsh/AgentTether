package hub

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"

	"agenttether/internal/protocol"
)

// ConfigureWorkerNetwork sets the addresses advertised after device authentication.
// The certificate is public trust material included in new enrollment invitations.
func (s *Server) ConfigureWorkerNetwork(endpoints protocol.WorkerEndpoints, certificate []byte) error {
	if err := endpoints.Validate(s.origin); err != nil {
		return err
	}
	if origin := s.mobileWebOrigin; origin != "" && (endpoints.Tunnel == origin) != (s.workerEndpoints.Tunnel == origin) {
		return errors.New("configure shared Worker endpoints before creating the public handler")
	}
	if len(certificate) != 0 {
		trust, err := workerInvitationCertificate(certificate)
		if err != nil {
			return err
		}
		s.workerCertificate = trust
	}
	s.workerEndpoints = endpoints
	return nil
}

func workerInvitationCertificate(certificate []byte) (string, error) {
	if len(certificate) == 0 {
		return "", nil
	}
	block, _ := pem.Decode(certificate)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("Worker invitations require a PEM certificate")
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(block)), nil
}

// WorkerHandler is the isolated ingress for an optional private VPN or HTTPS proxy.
func (s *Server) WorkerHandler() http.Handler {
	mux := http.NewServeMux()
	s.workerRoutes(mux, "tunnel")
	return securityHeaders(s.origin, mux)
}

func (s *Server) workerRoutes(mux *http.ServeMux, connection string) {
	if s.cluster != nil {
		mux.HandleFunc("POST "+replicaRoute, s.clusterExchange)
		mux.HandleFunc("POST "+memberRelay, s.relayMember)
		mux.HandleFunc("POST "+skillAdminRelay, s.relaySkillAdmin)
		mux.HandleFunc("GET /v1/workers/hub-standby", s.workerStandby)
	}
	s.registerHubJoinPublic(mux)
	mux.HandleFunc("GET /v1/workers/member-tasks/{id}", s.memberLease)
	mux.HandleFunc("POST /v1/workers/workflow-tasks/{task}/bundle", s.workflowBundleUpload)
	mux.HandleFunc("GET /v1/workers/workflow-tasks/{task}/bundle", s.workflowBundleDownload)
	mux.HandleFunc("GET /v1/workers/identity", func(w http.ResponseWriter, _ *http.Request) {
		write(w, http.StatusOK, map[string]any{"hub": s.workerIdentity(), "version": protocol.Version})
	})
	mux.HandleFunc("POST /v1/workers/enroll", s.enrollment)
	mux.HandleFunc("GET /v1/workers/connect", func(w http.ResponseWriter, r *http.Request) {
		s.connect(w, r, connection)
	})
	mux.HandleFunc("POST /v1/workers/updates/check", s.workerUpdateRoute(s.checkWorkerUpdate))
	mux.HandleFunc("POST /v1/workers/updates/report", s.workerUpdateRoute(s.reportWorkerUpdate))
	mux.HandleFunc("GET /v1/workers/updates/{id}/package", s.workerUpdateRoute(s.workerUpdatePackage))
	mux.HandleFunc("POST /v1/workers/sessions/{thread}/attachments", s.uploadObservedAttachment)
	mux.HandleFunc("POST /v1/workers/local-report/{read}", s.receiveLocalReport)
	mux.HandleFunc("POST /v1/workers/session-diff/{read}", s.receiveSessionDiff)
	mux.HandleFunc("GET /v1/workers/replies/{reply}/attachments/{attachment}", s.workerReplyAttachment)
	mux.HandleFunc("POST "+protocol.WorkerSkillsPath+"/control", s.skillControl)
	mux.HandleFunc("POST "+protocol.WorkerSkillsPath+"/enroll", s.enrollSkills)
	mux.HandleFunc("GET "+protocol.WorkerSkillsPath, s.workerSkillManifest)
	mux.HandleFunc("POST "+protocol.WorkerSkillsPath, s.pushWorkerSkills)
	mux.HandleFunc("GET "+protocol.WorkerSkillsPath+"/{digest}", s.workerSkillContent)
}
