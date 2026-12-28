package newsletter

// Metadata is shared by single-channel lookups, directory pages and subscriptions.
type Metadata struct {
	ID    string `json:"id"`
	State struct {
		Type string `json:"type"`
	} `json:"state"`
	ThreadMeta ThreadMetadata  `json:"thread_metadata"`
	ViewerMeta *ViewerMetadata `json:"viewer_metadata"`
}

type ViewerMetadata struct {
	Mute string `json:"mute"`
	Role string `json:"role"`
}

type ThreadMetadata struct {
	CreationTime      int64    `json:"creation_time,string"`
	InviteCode        string   `json:"invite"`
	Name              Text     `json:"name"`
	Description       Text     `json:"description"`
	SubscriberCount   int      `json:"subscribers_count,string"`
	VerificationState string   `json:"verification"`
	Picture           *Picture `json:"picture"`
	Preview           Picture  `json:"preview"`
	Settings          struct {
		ReactionCodes struct {
			Value string `json:"value"`
		} `json:"reaction_codes"`
	} `json:"settings"`
}

type Text struct {
	Text       string `json:"text"`
	ID         string `json:"id"`
	UpdateTime int64  `json:"update_time,string"`
}

type Picture struct {
	URL        string `json:"url"`
	ID         string `json:"id"`
	Type       string `json:"type"`
	DirectPath string `json:"direct_path"`
	Hash       []byte `json:"hash"`
}
