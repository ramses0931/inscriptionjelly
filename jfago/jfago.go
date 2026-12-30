// Package jfago lit une copie de la base de jfa-go. Les noms de types et de champs sont ceux de jfa-go : ils servent de clés dans la base.
package jfago

import (
	"encoding/gob"
	"errors"
	"time"

	"github.com/hrfee/mediabrowser"
	"github.com/timshannon/badgerhold/v4"
)

type Activity struct {
	ID         string `badgerhold:"key"`
	Type       int    `badgerhold:"index"`
	UserID     string
	SourceType int
	Source     string
	InviteCode string
	Value      string
	Time       time.Time
	IP         string
}
type UserExpiry struct {
	JellyfinID string `badgerhold:"key"`
	Expiry     time.Time
}
type EmailAddress struct {
	Addr           string `badgerhold:"index"`
	Label          string
	Contact, Admin bool
	JellyfinID     string `badgerhold:"key"`
}
type CustomContent struct {
	Name    string `badgerhold:"key"`
	Enabled bool
	Content string
}
type announcementTemplate struct{ Name, Subject, Message string }
type ProfileDTO struct {
	Name          string `badgerhold:"key"`
	Policy        mediabrowser.Policy
	Configuration mediabrowser.Configuration
	Displayprefs  map[string]any
}
type Profile struct {
	ProfileDTO
	Admin                   bool
	LibraryAccess, FromUser string
	Homescreen, Default     bool
}
type SentToList struct{ Success []string }
type Invite struct {
	Code                                         string `badgerhold:"key"`
	Created                                      time.Time
	NoLimit                                      bool
	RemainingUses                                int
	ValidTill                                    time.Time
	UserExpiry                                   bool
	UserMonths, UserDays, UserHours, UserMinutes int
	SendTo                                       string
	SentTo                                       SentToList
	UsedBy                                       [][]string
	Profile, Label, UserLabel                    string
	IsReferral                                   bool
}

type Data struct {
	Emails    []EmailAddress
	Expiries  []UserExpiry
	Invites   []Invite
	Profiles  []Profile
	Activity  []Activity
	Content   []CustomContent
	Templates []announcementTemplate
}

func Read(dir string) (*Data, error) {
	gob.Register(map[string]any{})
	gob.Register([]any{})
	o := badgerhold.DefaultOptions
	o.Dir, o.ValueDir, o.Logger = dir, dir, nil
	h, err := badgerhold.Open(o)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	d := &Data{}
	return d, errors.Join(h.Find(&d.Emails, nil), h.Find(&d.Expiries, nil), h.Find(&d.Invites, nil), h.Find(&d.Profiles, nil), h.Find(&d.Activity, nil), h.Find(&d.Content, nil), h.Find(&d.Templates, nil))
}
