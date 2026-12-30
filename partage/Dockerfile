# Image vide : elle ne contient que le programme, rien n'est téléchargé d'Internet.
FROM scratch
ARG PROCESSEUR=amd64
ADD programme-${PROCESSEUR}.tar.gz /
EXPOSE 8058
ENTRYPOINT ["/inscriptions"]
