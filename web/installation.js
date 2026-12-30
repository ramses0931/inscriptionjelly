// Assistant de première installation.
const isWeb = (u) => { try { const p = new URL(u); return /^https?:$/.test(p.protocol) && !p.search && !p.hash && !p.username; } catch (e) { return false; } };
const TITLES = { choix: 'Bienvenue', 1: 'Jellyfin', 2: 'Général', 3: 'Mails', 4: 'Comptes', 5: 'Terminé' };
class Installation extends Vue {
  constructor() {
    super();
    this.state = { step: '', logo: '', error: '', note: '', busy: false, backups: [], save: '', users: [], jellyfinURL: '', jellyfinUser: '', tech: '', serverName: '', publicURL: location.origin, jellyfinPublic: '', fromMail: '', smtp: '', smtpHost: '', smtpEnc: 'ssl', smtpPort: '465', smtpUser: '', imapHost: '', adv: false, prov: {}, to: '', sent: '', newYears: '1', newMonths: '0', newDays: '0', kind: 'new', model: '', refName: 'modele', folders: [], picked: [], like: '', restored: false };
    api('installation/debut', {}).then((j) => { const l = (j.backups || []).map((v) => { const m = v.match(/-(\d{4})(\d\d)(\d\d)-(\d\d)(\d\d)/); return { v, n: m ? `${m[3]}/${m[2]}/${m[1]} à ${m[4]}:${m[5]}` : v }; }); this.setState({ step: l.length ? 'choix' : 1, backups: l, save: l.length ? l[0].v : '' }); }, (e) => this.setState({ step: 1, error: e.message }));
  }
  go(step, more) { this.setState({ step, error: '', note: '', sent: '', ...more }); queueMicrotask(() => { scrollTo(0, 0); document.getElementById('titre').focus({ preventScroll: true }); }); }
  values() {
    const s = this.state, mail = s.smtpHost.trim() ? { smtpHost: s.smtpHost, smtpPort: +s.smtpPort, smtpEnc: s.smtpEnc, smtpUser: s.smtpUser.trim() || s.fromMail, imapHost: s.imapHost, fromMail: s.fromMail, fromName: s.serverName } : {};
    return { serverName: s.serverName, publicURL: s.publicURL.trim(), jellyfinURL: s.jellyfinURL.trim(), jellyfinPublic: s.jellyfinPublic.trim(), jellyfinUser: s.jellyfinUser, newYears: +s.newYears, newMonths: +s.newMonths, newDays: +s.newDays, ...mail };
  }
  // Le fournisseur est reconnu pendant la saisie de l'adresse
  ask(mail) { clearTimeout(this.timer); if (!isMail(mail.trim())) { if (this.state.prov.name) this.setState({ prov: {} }); return; } this.timer = setTimeout(async () => { try { const prov = await api('installation/fournisseur', { mail: mail.trim() }); if (this.state.fromMail === mail) this.setState({ prov }); } catch (e) {} }, 500); }
  async call(path, more, then) {
    if (this.lock) return; this.lock = true; this.setState({ busy: path, error: '', sent: '' });
    try { const j = await api('installation/' + path, more); this.setState({ busy: false }); then(j); } catch (e) { this.setState({ busy: false, error: e.message }); }
    this.lock = false;
  }
  late() {
    const s = this.state, y = +s.newYears, m = +s.newMonths, d = +s.newDays; if (!(y || m || d)) return [];
    return s.users.filter((u) => { if (u.Admin || u.Off || !u.Last || s.kind === 'old' && u.ID === s.model) return false; const t = new Date(u.Last), day = t.getDate(); t.setDate(1); t.setMonth(t.getMonth() + y * 12 + m); t.setDate(Math.min(day, new Date(t.getFullYear(), t.getMonth() + 1, 0).getDate()) + d); return t < new Date(); });
  }
  renderVals() {
    const s = this.state, set = (k) => (e) => this.setState({ [k]: e.target.value, error: '', sent: '' }), on = (f) => (e) => { e.preventDefault(); f(); }, fail = (error) => this.setState({ error });
    const old = s.kind === 'old' ? s.users.find((u) => u.ID === s.model) : null, num = +s.step || 0, late = s.step === 4 ? this.late() : [], span = [[+s.newYears, 'an', 'ans'], [+s.newMonths, 'mois', 'mois'], [+s.newDays, 'jour', 'jours']].filter((x) => x[0]).map((x) => x[0] + ' ' + x[x[0] > 1 ? 2 : 1]).join(', ');
    const out = { ...s, num, title: TITLES[s.step], server: s.serverName, logoSrc: s.logo ? 'data:image/png;base64,' + s.logo : '', noLogo: !s.logo, logoText: s.logo ? 'Changer de logo' : 'Choisir un logo', pickLogo: () => chooseLogo().then((logo) => this.setState({ logo, error: '' }), (e) => fail(e.message)), dropLogo: () => this.setState({ logo: '' }), busy: !!s.busy, dots: [1, 2, 3, 4, 5].map((n) => ({ c: n <= num ? 'on' : 'off' })), sChoice: s.step === 'choix', back: () => this.go(s.step - 1),
      label: s.busy ? 'Vérification…' : 'Tester et continuer', labelRestore: s.busy ? 'Restauration…' : 'Restaurer cette sauvegarde', labelMail: s.busy ? 'Envoi…' : 'Envoyer l\'essai', labelEnd: s.busy ? 'Installation…' : 'Terminer l\'installation',
      setEnc: (e) => this.setState({ smtpEnc: e.target.value, smtpPort: e.target.value === 'ssl' ? '465' : '587', error: '' }),
      fresh: () => this.go(1), goRestore: on(() => this.call('restaurer', { name: s.save }, () => this.go(5, { restored: true }))),
      goJellyfin: on(() => {
        if (!isWeb(s.jellyfinURL.trim())) return fail('Écris l\'adresse complète de Jellyfin, par exemple http://192.168.1.10:8096');
        if (!s.jellyfinUser.trim() || !s.tech) return fail('Écris l\'identifiant et le mot de passe d\'un administrateur de Jellyfin.');
        this.call('jellyfin', { values: { jellyfinURL: s.jellyfinURL, jellyfinUser: s.jellyfinUser }, tech: s.tech }, (j) => { const m = j.users.find((u) => !u.Admin && u.Name.toLowerCase() === 'modele'), kept = j.users.some((u) => u.ID === s.model), fs = j.folders || [], same = fs.length === s.folders.length && fs.every((x, i) => x.ID === s.folders[i].ID); this.go(2, { users: j.users, refName: !s.refName.trim() || j.users.some((u) => u.Name.toLowerCase() === s.refName.trim().toLowerCase()) ? nomLibre(j.users) : s.refName, folders: fs, picked: same ? s.picked : fs.map((x) => x.ID), like: j.users.some((u) => u.Admin && u.ID === s.like) ? s.like : (j.users.find((u) => u.Admin && u.Name.toLowerCase() === s.jellyfinUser.trim().toLowerCase()) || {}).ID || '', kind: kept ? s.kind : j.users.some((u) => !u.Admin) ? 'old' : 'new', model: kept ? s.model : m ? m.ID : '', serverName: j.server, jellyfinPublic: s.jellyfinPublic || s.jellyfinURL.trim(), note: `Connexion réussie : Jellyfin ${j.version || ''}, ${j.users.length} compte${j.users.length > 1 ? 's' : ''}.` }); });
      }),
      goGeneral: on(() => { if (!isWeb(s.publicURL.trim()) || !isWeb(s.jellyfinPublic.trim())) return fail('Écris les deux adresses en entier, en commençant par http:// ou https://'); this.go(3); }),
      simple: !s.adv, labelSmtp: s.busy ? 'Recherche et envoi…' : s.adv ? 'Continuer' : 'Tester et continuer', advText: s.adv ? 'Réglage simple' : 'Réglages avancés', flipAdv: () => this.setState({ adv: !s.adv, error: '', sent: '' }), provName: s.prov.name ? 'Fournisseur reconnu : ' + s.prov.name : '', provHelp: s.prov.help || 'Rien d\'autre à régler.', provLink: s.prov.link || '', provClass: s.prov.blocked ? 'warn' : 'q',
      goMail: on(() => { if (!s.adv) { const fromMail = s.fromMail.trim(), to = s.to.trim() || fromMail; if (!isMail(fromMail)) return fail('Écris une adresse d\'expédition valide, ou passe cette étape.'); if (!s.smtp) return fail('Écris le mot de passe de cette adresse.'); if (!isMail(to)) return fail('L\'adresse qui reçoit l\'essai n\'est pas valide.'); return this.call('mail-simple', { values: { ...this.values(), smtpHost: '', fromMail: '' }, mail: fromMail, smtp: s.smtp, to, logo: s.logo }, (j) => this.go(4, { ...j, smtpPort: String(j.smtpPort), note: 'Mail d\'essai envoyé à ' + to + '. Regarde aussi dans les spams.' })); } const m = this.mailError(); if (m) return fail(m); this.go(4); }),
      skipMail: () => this.go(4, { smtpHost: '', fromMail: '', smtp: '', smtpUser: '', imapHost: '', prov: {} }),
      tryMail: () => { const m = this.mailError() || (isMail(s.to.trim()) ? '' : 'Écris l\'adresse qui doit recevoir l\'essai.'); if (m) return fail(m); this.call('mail', { values: this.values(), tech: s.tech, smtp: s.smtp, to: s.to.trim(), logo: s.logo }, () => this.setState({ sent: 'Mail envoyé à ' + s.to.trim() + '. Regarde aussi dans les spams.' })); },
      spanText: span ? `Un compte sans activité pendant ${span} est désactivé automatiquement. Chaque utilisation repousse la date.` : 'Tout est à 0 : les comptes n\'expirent pas.',
      hasLate: late.length > 0, lateText: (late.length > 1 ? `${late.length} comptes dépassent déjà ce délai et seront désactivés dès la fin de l'installation : ` : 'Un compte dépasse déjà ce délai et sera désactivé dès la fin de l\'installation : ') + late.slice(0, 8).map((u) => u.Name).join(', ') + (late.length > 8 ? '…' : '.'),
      models: s.users.filter((u) => !u.Admin).map((u) => ({ ...u, on: u.ID === s.model })), hasModels: s.users.some((u) => !u.Admin), isNew: s.kind === 'new', isOld: s.kind === 'old', setKindNew: () => this.setState({ kind: 'new', error: '' }), setKindOld: () => this.setState({ kind: 'old', error: '' }),
      admins: s.users.filter((u) => u.Admin).map((u) => ({ ...u, on: u.ID === s.like })), manyAdmins: s.users.filter((u) => u.Admin).length > 1, face: (s.users.find((u) => u.ID === s.like) || {}).Name || '',
      libs: s.folders.map((x) => ({ n: x.Name, on: s.picked.includes(x.ID), flip: () => this.setState((t) => ({ error: '', picked: t.picked.includes(x.ID) ? t.picked.filter((y) => y !== x.ID) : [...t.picked, x.ID] })) })), hasLibs: s.folders.length > 0,
      rights: droits(old && old.Rights), rightsClass: old && old.Rights && (old.Rights.Download || old.Rights.Delete) ? 'warn' : 'q',
      goEnd: on(() => { if (s.kind === 'old' && !old) return fail('Choisis le compte qui sert de modèle aux nouveaux comptes.'); if (s.kind === 'new' && !s.refName.trim()) return fail('Donne un nom au compte modèle.'); if (s.kind === 'new' && s.folders.length && !s.picked.length) return fail('Choisis au moins une bibliothèque.'); this.call('fin', { values: this.values(), tech: s.tech, smtp: s.smtp, ...(s.kind === 'old' ? { model: s.model } : { new: { name: s.refName, folders: s.picked, like: s.like } }), logo: s.logo }, () => this.go(5, { tech: '', smtp: '' })); }),
      doneText: s.restored ? 'La sauvegarde est restaurée. Connecte-toi avec ton compte administrateur Jellyfin.' : 'L\'application est prête. Connecte-toi avec un compte administrateur Jellyfin.', hasSum: !s.restored,
      sum: [['Serveur', s.serverName], ['Logo', s.logo ? 'Personnalisé' : 'Aucun'], ['Adresse', s.publicURL], ['Jellyfin', s.jellyfinURL], ['Comptes trouvés', String(s.users.length)], ['Mails', s.smtpHost ? s.fromMail : 'À régler plus tard'], ['Expiration', span || 'Aucune'], ['Nouveaux comptes', 'Comme ' + (old ? old.Name : s.refName.trim())]].map(([n, v]) => ({ n, v })) };
    for (const n of [1, 2, 3, 4, 5]) out['s' + n] = s.step === n;
    for (const k of ['save', 'jellyfinURL', 'jellyfinUser', 'tech', 'publicURL', 'jellyfinPublic', 'fromMail', 'smtp', 'smtpHost', 'smtpPort', 'smtpUser', 'to', 'newYears', 'newMonths', 'newDays', 'model', 'refName', 'like']) out['set' + k[0].toUpperCase() + k.slice(1)] = set(k);
    out.setFromMail = (e) => { const v = e.target.value; this.setState({ fromMail: v, smtpHost: s.adv ? s.smtpHost : '', error: '', sent: '' }); this.ask(v); }; out.setSmtpHost = (e) => this.setState({ smtpHost: e.target.value, imapHost: '', error: '', sent: '' });
    return out;
  }
  mailError() { const s = this.state; return !isMail(s.fromMail.trim()) ? 'Écris une adresse d\'expédition valide, ou passe cette étape.' : !s.smtpHost.trim() || !(+s.smtpPort > 0) ? 'Écris le serveur d\'envoi et son port.' : ''; }
}
const app = new Installation(); app.draw();