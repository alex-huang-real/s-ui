package model

// Stable keys are namespaced by legacy owner, never by a mutable display name.
// The referenced legacy rows keep secrets, runtime state and usage cursors.
type AccessServer struct {
	Key        string `gorm:"primaryKey"`
	RemoteID   uint   `gorm:"uniqueIndex"`
	Name       string
	Enabled    bool
	Generation uint64
}
type AccessRoute struct {
	Key       string `gorm:"primaryKey"`
	ServerKey string `gorm:"uniqueIndex:idx_access_tag"`
	Tag       string `gorm:"uniqueIndex:idx_access_tag"`
	Protocol  string
	LocalID   uint
	Enabled   bool
	Binding   string
	Server    *AccessServer `gorm:"foreignKey:ServerKey;references:Key;constraint:OnDelete:CASCADE" json:"-"`
}
type AccessGrant struct {
	ClientID  uint   `gorm:"primaryKey;autoIncrement:false"`
	RouteKey  string `gorm:"primaryKey;index"`
	Position  int
	Version   uint64
	Source    string
	Confirmed string
	Client    *Client      `gorm:"foreignKey:ClientID;references:Id;constraint:OnDelete:CASCADE" json:"-"`
	Route     *AccessRoute `gorm:"foreignKey:RouteKey;references:Key;constraint:OnDelete:CASCADE" json:"-"`
}

// The last event is also the optimistic version of the complete access catalog.
type AccessEvent struct {
	ID           uint64 `gorm:"primaryKey;autoIncrement"`
	Mode, Action string
	At           int64
}
