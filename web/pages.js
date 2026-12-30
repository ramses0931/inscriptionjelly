// Pages publiques : connexion, invitation, réinitialisation, Mon compte.
const listRules = (rules, a, b) => [...rules.map((r) => [r.text, okRule(r, a)]), ['Les deux sont identiques', !!a && a === b]].map(([n, ok]) => ({ n, ok, s: ok ? 'Oui' : 'Pas encore', c: ok ? '#9bd8ff' : '#bababa' }));
const VUES = {
  connexion: class extends Vue {
    constructor() { super(); this.state = { server: '', note: '', error: '', user: '', pass: '', card: '', busy: false }; api('info').then((j) => { document.title = j.name; this.setState({ server: j.name, card: j.loginCard }); }).catch((e) => this.setState({ error: e.message })); }
    renderVals() {
      const s = this.state, set = (k) => (e) => this.setState({ [k]: e.target.value, error: '' });
      return { ...s, hasCard: !!s.card, setUser: set('user'), setPass: set('pass'), label: s.busy ? 'Connexion…' : 'Se connecter',
        go: async (e) => {
          e.preventDefault(); if (this.lock) return; if (!s.user.trim() || !s.pass) return this.setState({ error: 'Écris ton identifiant et ton mot de passe.' });
          this.lock = true; this.setState({ busy: true, error: '', note: '' });
          try { const j = await api('login', { name: s.user.trim(), password: s.pass }); location.href = j.admin && !location.hash.includes('compte') ? '/' : '/mon-compte'; } catch (x) { this.setState({ busy: false, pass: '', error: x.message }); }
          this.lock = false;
        },
        reset: async () => { if (!s.user.trim()) return this.setState({ error: 'Écris d\'abord ton identifiant ou ton adresse mail, puis clique à nouveau.' }); try { await api('forgot', { name: s.user.trim() }); this.setState({ error: '', note: 'Si ce compte existe et a une adresse mail, un lien valable 30 minutes vient de partir. Regarde aussi dans les spams.' }); } catch (x) { this.setState({ error: x.message }); } } };
    }
  },
  invitation: class extends Vue {
    constructor() { super(); this.code = decodeURIComponent(location.pathname.split('/').pop()); this.state = { server: '', name: '', mail: '', pw: '', pw2: '', rules: [], error: '', bad: '', ready: false, done: null, lock: undefined }; api('invite/' + encodeURIComponent(this.code)).then((j) => { document.title = 'Créer un compte - ' + j.server; this.setState({ server: j.server, help: j.help, rules: j.rules, card: j.card, ready: true, end: j.expiry ? j.sliding ? 'Sans activité, ton compte expirera le ' + jour(j.expiry) + '. Cette date est repoussée à chaque utilisation.' : 'Ton compte expirera le ' + quand(j.expiry) + '.' : '', ...(j.mail ? { mail: j.mail, lock: 'readonly', fixed: true } : {}) }); }).catch((e) => { this.setState({ bad: e.message }); api('info').then((j) => this.setState({ server: j.name })).catch(() => {}); }); }
    renderVals() {
      const s = this.state, set = (k) => (e) => this.setState({ [k]: e.target.value, error: '' }), rules = listRules(s.rules, s.pw, s.pw2), d = s.done || {};
      return { ...s, form: s.ready && !s.done, hasCard: !!s.card, rules, setName: set('name'), setMail: (e) => { if (!s.lock) set('mail')(e); else e.target.value = s.mail; }, setPw: set('pw'), setPw2: set('pw2'), label: s.busy ? 'Création du compte…' : 'Créer le compte',
        doneText: d.text, doneCard: d.card, hasDoneCard: !!d.card, info: d.welcome ? 'Un mail de bienvenue t\'est envoyé. Regarde aussi dans les spams.' : '', jellyfin: safeHref(d.jellyfin),
        submit: async (e) => {
          e.preventDefault(); if (this.busy) return;
          const error = !s.name.trim() ? 'Choisis un nom d\'utilisateur.' : !isMail(s.mail.trim()) ? 'Vérifie ton adresse mail.' : rules.some((r) => !r.ok) ? 'Le mot de passe ne respecte pas toutes les règles.' : '';
          if (error) return this.setState({ error }); this.busy = true; this.setState({ busy: true, error: '' });
          try { const j = await api('signup', { code: this.code, name: s.name.trim(), mail: s.mail.trim(), password: s.pw }); this.setState({ busy: false, done: j, pw: '', pw2: '' }); } catch (x) { this.setState({ busy: false, error: x.message }); }
          this.busy = false;
        } };
    }
  },
  manuel: class extends Vue {
    constructor() {
      super(); this.state = { server: '', q: '', open: false }; const show = () => setTimeout(() => this.show());
      api('info').then((j) => { document.title = 'Aide de l\'administration - ' + j.name; this.setState({ server: j.name }); show(); }, show);
      addEventListener('hashchange', show); addEventListener('beforeprint', () => this.unfold(true));
    }
    show() { const d = location.hash.length > 1 && document.getElementById(location.hash.slice(1)); if (!d) return; if (this.state.q) { this.setState({ q: '' }); return setTimeout(() => this.show()); } if (d.localName === 'details') d.open = true; d.scrollIntoView(); }
    unfold(on) { document.querySelectorAll('.help details').forEach((d) => { d.open = on; }); this.setState({ open: on }); }
    // La recherche ignore les accents et garde les réponses qui contiennent tous les mots.
    draw() {
      super.draw(); const flat = (t) => t.normalize('NFD').replace(/[\u0300-\u036f]/g, '').replace(/’/g, '\'').toLowerCase(), words = flat(this.state.q).split(/\s+/).filter(Boolean); let n = 0;
      document.querySelectorAll('.help section').forEach((s) => { const h = flat(s.querySelector('h2').textContent); let some = false; s.querySelectorAll('details').forEach((d) => { const t = h + ' ' + flat(d.textContent), on = words.every((w) => t.includes(w)); d.hidden = !on; if (on) { some = true; n++; } }); s.hidden = !some; });
      document.querySelector('.help nav').hidden = words.length > 0; document.getElementById('trouve').textContent = !words.length ? '' : n ? n + ' réponse' + (n > 1 ? 's' : '') + ' trouvée' + (n > 1 ? 's' : '') + '.' : 'Aucune réponse trouvée. Essaie un autre mot.';
    }
    renderVals() { const s = this.state; return { ...s, find: (e) => this.setState({ q: e.target.value }), allText: s.open ? 'Tout fermer' : 'Tout ouvrir', all: () => this.unfold(!s.open), print: () => { this.unfold(true); setTimeout(() => print(), 50); } }; }
  },
  oubli: class extends Vue {
    constructor() { super(); this.state = { server: '', mail: '', error: '', busy: false, done: false }; api('info').then((j) => { document.title = 'Mot de passe oublié - ' + j.name; this.setState({ server: j.name }); }).catch((e) => this.setState({ error: e.message })); }
    renderVals() {
      const s = this.state;
      return { ...s, form: !s.done, label: s.busy ? 'Envoi…' : 'Recevoir le lien', setMail: (e) => this.setState({ mail: e.target.value, error: '' }), again: () => this.setState({ done: false, mail: '' }),
        submit: async (e) => {
          e.preventDefault(); if (this.busy) return; const mail = s.mail.trim(); if (!isMail(mail)) return this.setState({ error: 'Écris une adresse mail valide.' });
          this.busy = true; this.setState({ busy: true, error: '' });
          try { await api('forgot', { name: mail }); this.setState({ busy: false, done: true, mail }); } catch (x) { this.setState({ busy: false, error: x.message }); }
          this.busy = false;
        } };
    }
  },
  reinitialiser: class extends Vue {
    constructor() { super(); this.token = location.hash.slice(1); history.replaceState(null, '', location.pathname); this.state = { server: '', pw: '', pw2: '', rules: [], error: this.token ? '' : 'Ce lien est incomplet. Demande-en un nouveau.', done: false }; api('info').then((j) => { document.title = j.name; this.setState({ server: j.name, rules: j.rules }); }).catch((e) => this.setState({ error: e.message })); }
    renderVals() {
      const s = this.state, set = (k) => (e) => this.setState({ [k]: e.target.value, error: '' }), rules = listRules(s.rules, s.pw, s.pw2);
      return { ...s, form: !s.done, rules, setPw: set('pw'), setPw2: set('pw2'), submit: async (e) => { e.preventDefault(); if (this.busy) return; if (rules.some((r) => !r.ok)) return this.setState({ error: 'Le mot de passe ne respecte pas toutes les règles.' }); this.busy = true; try { const j = await api('reset', { token: this.token, password: s.pw }); this.setState({ done: true, jellyfin: safeHref(j.jellyfin), pw: '', pw2: '', error: '' }); } catch (x) { this.setState({ error: x.message }); } this.busy = false; } };
    }
  },
  'mon-compte': class extends Vue {
    constructor() { super(); this.state = { me: null, note: '', error: '', merr: '', p0: '', p1: '', p2: '', edit: false, mail: '', mp: '' }; this.load(); }
    async load() { try { const me = await api('me'); document.title = 'Mon compte - ' + me.server; this.setState({ me, mail: me.mail }); } catch (e) { if (e.code === 401) location.href = '/connexion#compte'; else this.setState({ note: e.message }); } }
    async saveMail(mail, contact, ok) { try { await api('me/mail', { mail, contact, current: this.state.mp }); this.setState({ edit: false, mp: '', merr: '', note: ok }); await this.load(); } catch (e) { this.setState({ merr: e.message }); } }
    renderVals() {
      const s = this.state, m = s.me || { rules: [] }, set = (k) => (e) => this.setState({ [k]: e.target.value, error: '', merr: '' }), days = m.expiry ? Math.max(0, Math.ceil((new Date(m.expiry) - Date.now()) / 864e5)) : null;
      return { ...s, ready: !!s.me, server: m.server, hello: s.me ? 'Bonjour ' + m.name : '', admin: m.admin, hasCard: !!m.card, card: m.card, s0: set('p0'), s1: set('p1'), s2: set('p2'),
        big: days === null ? 'Sans limite' : days + (days > 1 ? ' jours' : ' jour'), small: days === null ? 'Ce compte n\'a pas de date d\'expiration.' : 'avant l\'expiration, le ' + (m.expiry ? jour(m.expiry) : '') + '.' + (m.sliding ? ' Cette date est repoussée à chaque utilisation.' : ''),
        cur: m.mail || 'aucune', hasMail: !!m.mail, on: !!m.contact, use: m.contact ? 'Contact activé' : 'Contact désactivé', bg: m.contact ? '#9bd8ff' : 'transparent', fg: m.contact ? '#0c2433' : '#f2f2f2',
        flip: () => this.saveMail(m.mail, !m.contact, m.contact ? 'Tu ne recevras plus les annonces.' : 'Tu recevras les annonces.'), openEdit: () => this.setState({ edit: !s.edit, merr: '', mail: m.mail }), setMail: set('mail'), setMp: set('mp'),
        saveMail: (e) => { e.preventDefault(); if (!isMail(s.mail.trim())) return this.setState({ merr: 'Écris une adresse mail valide.' }); this.saveMail(s.mail.trim(), m.contact, 'Adresse mail enregistrée.'); },
        change: async (e) => {
          e.preventDefault(); if (this.busy) return; const error = !s.p0 ? 'Saisis ton mot de passe actuel.' : m.rules.some((r) => !okRule(r, s.p1)) ? 'Il faut au moins : ' + m.rules.map((r) => r.text).join(', ') + '.' : s.p1 !== s.p2 ? 'Les deux mots de passe sont différents.' : '';
          if (error) return this.setState({ error }); this.busy = true;
          try { await api('me/password', { current: s.p0, password: s.p1 }); this.setState({ p0: '', p1: '', p2: '', error: '', note: 'Mot de passe changé.' }); scrollTo(0, 0); } catch (x) { this.setState({ error: x.message }); } this.busy = false;
        },
        logout: async () => { try { await api('logout', {}); } catch (e) {} location.href = '/connexion'; } };
    }
  },
};
const app = new VUES[document.body.dataset.page](); app.draw();
