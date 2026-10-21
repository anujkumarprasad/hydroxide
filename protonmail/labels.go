package protonmail

import (
	"net/http"
)

const (
	LabelInbox    = "0"
	LabelAllDraft = "1"
	LabelAllSent  = "2"
	LabelTrash    = "3"
	LabelSpam     = "4"
	LabelAllMail  = "5"
	LabelArchive  = "6"
	LabelSent     = "7"
	LabelDraft    = "8"
	LabelStarred  = "10"
)

type LabelType int

const (
	LabelMessage LabelType = 1
	LabelContact LabelType = 2
)

type Label struct {
	ID        string
	Name      string
	Color     string
	Display   int
	Type      LabelType
	Exclusive int
	Notify    int
	Order     int
}

func (c *Client) ListLabels() ([]*Label, error) {
	req, err := c.newRequest(http.MethodGet, "/labels", nil)
	if err != nil {
		return nil, err
	}

	var respData struct {
		resp
		Labels []*Label
	}
	if err := c.doJSON(req, &respData); err != nil {
		return nil, err
	}

	return respData.Labels, nil
}

func (c *Client) CreateLabel(label *Label) (*Label, error) {
	reqData := struct {
		Name      string
		Color     string
		Display   int
		Type      LabelType
		Exclusive int
	}{
		Name:      label.Name,
		Color:     label.Color,
		Display:   label.Display,
		Type:      label.Type,
		Exclusive: label.Exclusive,
	}
	req, err := c.newJSONRequest(http.MethodPost, "/labels", &reqData)
	if err != nil {
		return nil, err
	}

	var respData struct {
		resp
		Label *Label
	}
	if err := c.doJSON(req, &respData); err != nil {
		return nil, err
	}

	return respData.Label, nil
}

func (c *Client) UpdateLabel(id string, label *Label) (*Label, error) {
	color := label.Color
	if color == "" {
		color = "#7272a7"
	}
	reqData := struct {
		Name  string `json:",omitempty"`
		Color string `json:",omitempty"`
	}{
		Name:  label.Name,
		Color: color,
	}
	req, err := c.newJSONRequest(http.MethodPut, "/labels/"+id, &reqData)
	if err != nil {
		return nil, err
	}

	var respData struct {
		resp
		Label *Label
	}
	if err := c.doJSON(req, &respData); err != nil {
		return nil, err
	}

	return respData.Label, nil
}

func (c *Client) DeleteLabel(id string) error {
	req, err := c.newRequest(http.MethodDelete, "/labels/"+id, nil)
	if err != nil {
		return err
	}

	return c.doJSON(req, nil)
}

