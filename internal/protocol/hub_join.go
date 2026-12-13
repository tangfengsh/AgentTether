package protocol

const (
	HubJoinRequestRoute = "/v1/hub-pair/enroll"
	HubJoinClaimRoute   = "/v1/hub-pair/claim"
)

// HubJoinNode carries the standby's existing identity and advertised routes.
type HubJoinNode struct {
	Name     string `json:"name"`
	Identity string `json:"identity"`
	Web      string `json:"web"`
	Worker   string `json:"worker"`
	LAN      string `json:"lan"`
}

type HubJoinRequest struct {
	HubJoinNode
	PublicKey string `json:"publicKey"`
}

type HubJoinChallenge struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	Challenge string `json:"challenge"`
	ExpiresAt int64  `json:"expiresAt"`
}

type HubJoinClaim struct {
	ID    string `json:"id"`
	Proof string `json:"proof"`
}

// HubJoinGrant is only sent encrypted to the standby's enrollment key.
type HubJoinGrant struct {
	HubJoinNode
	Key           string `json:"key"`
	PrimaryWeb    string `json:"primaryWeb"`
	PrimaryWorker string `json:"primaryWorker"`
}
