package model

// RemoteNode keeps control credentials separate from the admin API DTO.
type RemoteNode struct {
	ID         uint   `gorm:"primaryKey;autoIncrement"`
	Name       string `gorm:"uniqueIndex"`
	Spec       string
	Seed       string `json:"-"`
	TokenHash  string `json:"-" gorm:"uniqueIndex"`
	Generation uint64
	Applied    string
	Published  string `json:"-"`
	Seen       int64
	Failure    string
	Usage      string
	Health     string
}
