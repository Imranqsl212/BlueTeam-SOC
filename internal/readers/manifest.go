package readers

// Permission describes data the host supplies to the converter. There is
// deliberately no runtime registration mechanism or downloaded plugin loader.
type Permission string

const ReadInput Permission = "read:input"

type Manifest struct {
	ID          string       `json:"id"`
	Version     int          `json:"version"`
	Permissions []Permission `json:"permissions"`
	Sample      string       `json:"sample"`
}

type profile struct {
	Manifest
	parse func(string) (record, error)
}

var profiles = []profile{
	{Manifest{"sysmon", 1, []Permission{ReadInput}, "testdata/sysmon.jsonl"}, func(s string) (record, error) { return windows("sysmon", s) }},
	{Manifest{"wazuh", 1, []Permission{ReadInput}, "testdata/wazuh.jsonl"}, func(s string) (record, error) { return windows("wazuh", s) }},
	{Manifest{"auth", 1, []Permission{ReadInput}, "testdata/auth.log"}, auth},
	{Manifest{"zeek", 1, []Permission{ReadInput}, "testdata/zeek.jsonl"}, zeek},
	{Manifest{"suricata", 1, []Permission{ReadInput}, "testdata/suricata.jsonl"}, suricata},
	{Manifest{"cloudtrail", 1, []Permission{ReadInput}, "testdata/cloudtrail.jsonl"}, cloudtrail},
	{Manifest{"endpoint", 1, []Permission{ReadInput}, "testdata/endpoint.jsonl"}, endpoint},
}

// Manifests returns copies in display order. Samples are package-relative.
func Manifests() []Manifest {
	out := make([]Manifest, 0, len(profiles))
	for _, p := range profiles {
		m := p.Manifest
		m.Permissions = append([]Permission(nil), m.Permissions...)
		out = append(out, m)
	}
	return out
}
