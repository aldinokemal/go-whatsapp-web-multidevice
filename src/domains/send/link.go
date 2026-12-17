package send

type LinkRequest struct {
	BaseRequest
	PreviewTitle        string `json:"preview_title,omitempty" form:"preview_title"`
	PreviewDescription  string `json:"preview_description,omitempty" form:"preview_description"`
	PreviewThumbnailURL string `json:"preview_thumbnail_url,omitempty" form:"preview_thumbnail_url"`
	Caption             string `json:"caption"`
	Link                string `json:"link"`
}
