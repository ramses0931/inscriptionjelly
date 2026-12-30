# inscriptionjelly

Gère les comptes d'un serveur **Jellyfin** : invitations, expirations, droits, mots de passe oubliés et annonces par mail. Interface en français. Processeurs Intel, AMD et ARM 64 bits.

## Installer sur un NAS Synology (DSM 7.2 ou plus récent)

1. Dans **File Station**, ouvre le dossier partagé `docker`. Crée un dossier `inscriptionjelly`.
2. Dans **Container Manager**, choisis **Projet > Créer**. Nom : `inscriptionjelly`. Chemin : le dossier que tu viens de créer. Source : créer un fichier docker-compose.yml.
3. Colle le texte ci-dessous, puis termine sans activer le portail web. Le NAS télécharge et démarre le logiciel.
4. Ouvre tout de suite `http://adresse-de-ton-nas:8056` et suis l'assistant. Tant qu'il n'est pas terminé, toute personne qui ouvre cette page peut faire l'installation à ta place.

```yaml
name: inscriptionjelly

services:
  inscriptionjelly:
    image: ramses0931/inscriptionjelly:latest
    # Télécharge la dernière version à chaque « Action > Créer ».
    pull_policy: always
    container_name: inscriptionjelly
    restart: unless-stopped
    environment:
      TZ: Europe/Paris
      DATA: /projet/data
    ports:
      # À gauche, le port sur le NAS : change-le s'il est déjà pris. Ne change pas 8058 à droite.
      - "8056:8058"
    volumes:
      # Le dossier « data », créé tout seul à côté de ce fichier, contiendra toutes tes données.
      - .:/projet
    # En cas de « permission denied » : enlève le # et mets les numéros de ton utilisateur.
    # user: "1026:100"
    read_only: true
    cap_drop:
      - ALL
    cap_add:
      - SETUID
      - SETGID
    security_opt:
      - no-new-privileges:true
    mem_limit: 512m
    healthcheck:
      test: ["CMD", "/inscriptions", "sante"]
      interval: 60s
      timeout: 5s
      retries: 3
      start_period: 60s
```

## À savoir

- Il faut l'identifiant et le mot de passe d'un compte administrateur de Jellyfin. Le mieux est d'en créer un réservé à ce logiciel.
- Pour l'adresse de Jellyfin, utilise celle du NAS sur ton réseau, par exemple `http://192.168.1.10:8096`. `localhost` ne fonctionne pas.
- **Le délai d'expiration s'applique aussi aux comptes qui existent déjà** : ceux qui n'ont pas servi depuis plus longtemps sont désactivés, jamais supprimés. L'assistant te dit combien sont concernés. Mets 0 partout pour ne pas en avoir.
- Pour l'ouvrir depuis Internet, n'ouvre pas le port 8056 sur ta box : passe par le proxy inversé de DSM, en https.
- jfa-go utilise le même port 8056 : arrête-le avant, ou change le port de gauche.

## Sauvegarder et mettre à jour

Toutes tes données sont dans le dossier `data`, créé tout seul dans `inscriptionjelly`. Copie-le régulièrement et garde cette copie privée.

Un message dans l'administration te prévient quand une nouvelle version existe. Pour mettre à jour : dans **Container Manager > Image**, clique sur **Mise à jour disponible** sur la ligne inscriptionjelly. Si DSM ne la propose pas encore : **Projet > inscriptionjelly > Arrêt**, puis **Action > Créer**. Tes données restent en place.

## Compiler et tester

Il faut Go 1.27 ou plus récent. Les pages web sont incluses dans le programme : rien d'autre à installer.

```
go test ./...
go build -trimpath -o inscriptions .
```

Le programme lit `DATA` (dossier des données, `/data` par défaut) et `PORT` (`8058` par défaut).

- `partager.ps1` fabrique le paquet ZIP pour Intel, AMD et ARM.
- `publier.ps1` met ce paquet en ligne sur Docker Hub.

L'image publiée : [ramses0931/inscriptionjelly](https://hub.docker.com/r/ramses0931/inscriptionjelly).

## Auteur original

InscriptionJelly s'inspire de **[jfa-go](https://github.com/hrfee/jfa-go)**, créé par **Harvey Tindall** ([hrfee](https://github.com/hrfee)) et publié sous licence MIT. Il utilise aussi sa bibliothèque [mediabrowser](https://github.com/hrfee/mediabrowser) pour dialoguer avec Jellyfin. Un grand merci pour ce travail.

Les licences des bibliothèques utilisées sont dans l'image, fichier `/LICENCES.txt`.
