// Petit moteur d'affichage : gabarit <template id="tpl"> + objet renderVals(), sans HTML fabriqué à partir de données.
const get = (p, s) => p.split('.').reduce((o, k) => o == null ? undefined : o[k], s);
const sub = (t, s) => { const m = t.match(/^\{\{\s*([\w$.]+)\s*\}\}$/); return m ? get(m[1], s) : t.replace(/\{\{\s*([\w$.]+)\s*\}\}/g, (_, p) => get(p, s) ?? ''); };
function build(node, s, out) {
  for (const c of node.childNodes) {
    if (c.nodeType === 3) { if (c.data.trim() || c.data === ' ') out.push(String(sub(c.data, s) ?? '')); continue; }
    if (c.nodeType !== 1) continue;
    if (c.localName === 'template') { if (c.dataset.for) for (const x of get(c.dataset.for, s) || []) build(c.content, { ...s, [c.dataset.as]: x }, out); else if (get(c.dataset.if, s)) build(c.content, s, out); continue; }
    const v = { t: c.localName, ns: c.namespaceURI, a: {}, e: {}, k: [] };
    for (const a of c.attributes) { const x = sub(a.value, s); if (/^on/.test(a.name)) v.e[a.name.slice(2)] = x; else v.a[a.name] = x; }
    build(c, s, v.k); out.push(v);
  }
  return out;
}
function patch(par, vs) {
  vs.forEach((v, i) => {
    let el = par.childNodes[i];
    if (typeof v === 'string') { if (el && el.nodeType === 3) { if (el.data !== v) el.data = v; } else { const n = document.createTextNode(v); el ? par.replaceChild(n, el) : par.append(n); } return; }
    if (!el || el.nodeType !== 1 || el.localName !== v.t || el._k !== v.a['data-key']) { const n = document.createElementNS(v.ns, v.t); el ? par.replaceChild(n, el) : par.append(n); el = n; el._e = {}; el._k = v.a['data-key']; }
    for (const a of [...el.attributes]) if (!(a.name in v.a) && !(a.name === 'open' && v.t === 'details')) el.removeAttribute(a.name);
    for (const k in v.a) {
      const x = v.a[k];
      if (k === 'value' && v.t !== 'option') { if (el.value !== String(x ?? '')) el.value = x ?? ''; } else if (k === 'checked') el.checked = !!x; else if (k === 'disabled') el.disabled = !!x;
      else if (k === 'data-html') { if (el._h !== x) { el._h = x; el.innerHTML = RT.clean(RT.parse(x || '')); } }
      else if (x === undefined || x === null || x === false && k !== 'aria-expanded' && k !== 'aria-pressed' && k !== 'aria-checked') el.removeAttribute(k); else if (el.getAttribute(k) !== String(x)) el.setAttribute(k, x);
    }
    for (const k in v.e) { const ev = k === 'change' && (v.t === 'textarea' || (v.t === 'input' && v.a.type !== 'checkbox')) ? 'input' : k; if (!(ev in el._e)) el.addEventListener(ev, (e) => el._e[ev] && el._e[ev](e)); el._e[ev] = v.e[k]; }
    for (const k in el._e) if (!(k in v.e) && !(k === 'input' && v.e.change)) el._e[k] = null;
    if (!v.t.includes('-') && !('data-html' in v.a)) patch(el, v.k);
  });
  while (par.childNodes.length > vs.length) par.lastChild.remove();
}
class Vue {
  constructor() { this.state = {}; this.queued = false; }
  setState(f) { this.state = { ...this.state, ...(typeof f === 'function' ? f(this.state) : f) }; if (!this.queued) { this.queued = true; queueMicrotask(() => { this.queued = false; this.draw(); }); } }
  draw() { patch(document.getElementById('app'), build(document.getElementById('tpl').content, this.renderVals(), [])); }
}
async function api(path, body) {
  let q, j = {};
  try { q = await fetch('/api/' + path, body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Inscriptions': '1' }, body: JSON.stringify(body) }); } catch (e) { throw Object.assign(new Error('Le serveur ne répond pas. Vérifie ta connexion.'), { code: 0 }); }
  try { j = await q.json(); } catch (e) { if (q.ok) j = {}; }
  if (!q.ok) throw Object.assign(new Error(j.erreur || 'Erreur ' + q.status + '.'), { code: q.status });
  return j;
}
// Choix d'un logo : image réduite dans la page, envoyée en PNG (base64).
let picker;
const chooseLogo = () => new Promise((done, fail) => {
  const no = () => fail(new Error('Cette image ne s\'ouvre pas. Choisis un fichier PNG, JPEG, WebP, GIF ou SVG.'));
  picker = document.createElement('input'); picker.type = 'file'; picker.accept = 'image/png,image/jpeg,image/webp,image/gif,image/svg+xml';
  picker.onchange = () => {
    const f = picker.files[0], r = new FileReader(), g = new Image(); if (!f) return; if (f.size > 20e6) return fail(new Error('Cette image dépasse 20 Mo.'));
    r.onerror = g.onerror = no; r.onload = () => { g.src = r.result; };
    g.onload = () => {
      const w = g.naturalWidth, h = g.naturalHeight; if (!w || !h) return no();
      const k = Math.min(306 / w, 176 / h, f.type.includes('svg') ? 99 : 1), c = document.createElement('canvas'); c.width = Math.max(1, Math.round(w * k)); c.height = Math.max(1, Math.round(h * k));
      const x = c.getContext('2d'); x.imageSmoothingQuality = 'high'; x.drawImage(g, 0, 0, c.width, c.height); done(c.toDataURL('image/png').split(',')[1]);
    };
    r.readAsDataURL(f);
  };
  picker.click();
});
const isMail = (t) => /^[^\s@<>,;]+@[^\s@<>,;]+\.[^\s@<>,;]+$/.test(t);
const okRule = (r, p) => (p.match(new RegExp(r.re, 'gu')) || []).length >= r.n;
const jour = (t) => new Date(t).toLocaleDateString('fr-FR'), quand = (t) => new Date(t).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' });
const safeHref = (u) => /^https?:\/\//i.test(u || '') ? u : undefined;
// Droits d'un compte en une ligne, comme Jellyfin les donne.
const droits = (r) => r ? 'Bibliothèques : ' + r.Libraries + ' · Téléchargement : ' + (r.Download ? 'oui' : 'non') + (r.Delete ? ' · Suppression autorisée dans Jellyfin' : '') : '';
// Nom libre proposé pour le compte modèle : modele, modele2, modele3…
const nomLibre = (users) => { const has = (n) => users.some((u) => u.Name.toLowerCase() === n); let n = 'modele'; for (let i = 2; has(n); i++) n = 'modele' + i; return n; };
