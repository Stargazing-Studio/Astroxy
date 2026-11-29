package config

import "github.com/google/uuid"

func (k APIKeyConfig) ClientID(scope string) string {
	if k.ID != "" {
		return k.ID
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("astroxy/client/"+scope+"/"+k.Name)).String()
}

func (c *Config) EnsureClientIDs() {
	for i := range c.Entry.APIKeys {
		c.Entry.APIKeys[i].ID = c.Entry.APIKeys[i].ClientID("default")
	}
	for i := range c.Entry.Profiles {
		p := &c.Entry.Profiles[i]
		if p.ID == "" {
			p.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("astroxy/profile/"+p.Name)).String()
			p.LegacyScope = p.Name
		}
		for j := range c.Entry.Profiles[i].APIKeys {
			c.Entry.Profiles[i].APIKeys[j].ID = c.Entry.Profiles[i].APIKeys[j].ClientID(c.Entry.Profiles[i].Name)
		}
	}
}

func (p ListenerProfile) ProfileID() string {
	if p.ID != "" {
		return p.ID
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("astroxy/profile/"+p.Name)).String()
}
