package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Groupe « administrators » de DSM : les dossiers partagés d'un Synology donnent souvent leurs droits à ce groupe.
const dsmAdmins = 101

// adopt abandonne les droits de root et prend l'identité du propriétaire du dossier de données.
// L'installation marche ainsi sur tout NAS sans chercher de numéro d'utilisateur. Sans effet si « user: » est fixé dans docker-compose.yml.
func adopt(dir string) error {
	if os.Getuid() != 0 {
		return nil
	}
	i, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) { // premier démarrage : le programme créera ce dossier avec l'identité du propriétaire du dossier parent
		i, err = os.Stat(filepath.Dir(dir))
	}
	if err != nil {
		return fmt.Errorf("le dossier de données est introuvable : %w", err)
	}
	s, ok := i.Sys().(*syscall.Stat_t)
	if !ok || s.Uid == 0 {
		return nil
	}
	uid, gid := int(s.Uid), int(s.Gid)
	if err = syscall.Setgroups([]int{gid, dsmAdmins}); err == nil {
		if err = syscall.Setgid(gid); err == nil {
			err = syscall.Setuid(uid)
		}
	}
	if err != nil {
		return fmt.Errorf("impossible de prendre l'identité %d:%d : %w", uid, gid, err)
	}
	logf("le programme utilise l'identité du propriétaire du dossier de données : %d:%d", uid, gid)
	return nil
}
