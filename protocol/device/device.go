// Package device describes already paired peers. Hello is not authentication.
package device

type Hello struct {
	DeviceID string `json:"device_id"`
	After    int64  `json:"after"`
}

func (Hello) Kind() string { return "device.hello" }

func (v Hello) Valid() bool { return v.DeviceID != "" && v.After >= 0 }

type Agent struct {
	Name         string   `json:"name"`
	Available    bool     `json:"available"`
	Capabilities []string `json:"capabilities"`
	Usage        *Usage   `json:"usage,omitempty"`
}

type Snapshot struct {
	// Native routing data is never part of the app-facing JSON view.
	LAN    []string `json:"-"`
	Push   []string `json:"push,omitempty"`
	Agents []Agent  `json:"agents"`
}

func (Snapshot) Kind() string { return "device.snapshot" }

func (v Snapshot) Valid() bool {
	for i, name := range v.Push {
		if name != "fcm" && name != "apns" || i > 1 || i == 1 && name == v.Push[0] {
			return false
		}
	}
	if v.Agents == nil || !ValidLAN(v.LAN) {
		return false
	}
	for _, a := range v.Agents {
		if a.Name == "" || a.Capabilities == nil || a.Usage != nil && (!a.Available || !a.Usage.ValidFor(a.Name)) {
			return false
		}
	}
	return true
}
