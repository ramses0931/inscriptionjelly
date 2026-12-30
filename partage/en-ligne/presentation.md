# inscriptionjelly

Gère les comptes d'un serveur **Jellyfin** : invitations, expirations, droits, mots de passe oubliés et annonces par mail. Interface en français. Processeurs Intel, AMD et ARM 64 bits.

## Installer sur un NAS Synology (DSM 7.2 ou plus récent)

1. Dans **File Station**, ouvre le dossier partagé `docker`. Crée un dossier `inscriptionjelly`.
2. Dans **Container Manager**, choisis **Projet > Créer**. Nom : `inscriptionjelly`. Chemin : le dossier que tu viens de créer. Source : créer un fichier docker-compose.yml.
3. Colle le texte ci-dessous, puis termine sans activer le portail web. Le NAS télécharge et démarre le logiciel.
4. Ouvre tout de suite `http://adresse-de-ton-nas:8056` et suis l'assistant. Tant qu'il n'est pas terminé, toute personne qui ouvre cette page peut faire l'installation à ta place.

```yaml
@@YML@@```

## À savoir

- Il faut l'identifiant et le mot de passe d'un compte administrateur de Jellyfin. Le mieux est d'en créer un réservé à ce logiciel.
- Pour l'adresse de Jellyfin, utilise celle du NAS sur ton réseau, par exemple `http://192.168.1.10:8096`. `localhost` ne fonctionne pas.
- **Le délai d'expiration s'applique aussi aux comptes qui existent déjà** : ceux qui n'ont pas servi depuis plus longtemps sont désactivés, jamais supprimés. L'assistant te dit combien sont concernés. Mets 0 partout pour ne pas en avoir.
- Pour l'ouvrir depuis Internet, n'ouvre pas le port 8056 sur ta box : passe par le proxy inversé de DSM, en https.
- jfa-go utilise le même port 8056 : arrête-le avant, ou change le port de gauche.

## Sauvegarder et mettre à jour

Toutes tes données sont dans le dossier `data`, créé tout seul dans `inscriptionjelly`. Copie-le régulièrement et garde cette copie privée.

Un message dans l'administration te prévient quand une nouvelle version existe. Pour mettre à jour : dans **Container Manager > Image**, clique sur **Mise à jour disponible** sur la ligne inscriptionjelly. Si DSM ne la propose pas encore : **Projet > inscriptionjelly > Arrêt**, puis **Action > Créer**. Tes données restent en place.

Ce programme s'inspire de jfa-go, de Harvey Tindall (licence MIT). Les licences des bibliothèques utilisées sont dans l'image, fichier `/LICENCES.txt`.
