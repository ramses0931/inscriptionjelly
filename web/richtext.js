// Éditeur de texte mis en forme (<rich-text>) : ce qui est à l'écran est ce qui est envoyé. Valeur = HTML filtré par liste blanche.
const RT = (() => {
  const TAGS = { P: 'p', DIV: 'p', BR: 'br', B: 'strong', STRONG: 'strong', I: 'em', EM: 'em', U: 'u', INS: 'u', S: 's', STRIKE: 's', DEL: 's', H1: 'h1', H2: 'h2', H3: 'h3', H4: 'h3', H5: 'h3', H6: 'h3', UL: 'ul', OL: 'ol', LI: 'li', A: 'a', HR: 'hr', SPAN: 'span', FONT: 'span', CODE: 'code', BLOCKQUOTE: 'blockquote', IMG: 'img' };
  const DROP = new Set(['SCRIPT', 'STYLE', 'TEMPLATE', 'IFRAME', 'OBJECT', 'EMBED', 'SVG', 'MATH', 'HEAD', 'TITLE', 'META', 'LINK', 'NOSCRIPT', 'TEXTAREA', 'SELECT', 'BUTTON']);
  const BLOCK = 'p,div,h1,h2,h3,h4,h5,h6,ul,ol,li,hr,blockquote,table';
  const COL = /^(#[0-9a-f]{3,8}|rgba?\([\d\s,.%]+\)|[a-z]{3,20})$/i;
  const CSS = { color: COL, 'background-color': COL, 'font-size': /^(x-small|small|medium|large|x-large|xx-large|\d{1,2}(\.\d+)?(px|pt))$/, 'text-align': /^(center|right|justify)$/, 'font-weight': /^(normal|bold|[4-9]00)$/, 'font-style': /^(normal|italic)$/, 'text-decoration-line': /^(underline|line-through|underline line-through)$/ };
  const SIZE = { 1: 'x-small', 2: 'small', 3: 'medium', 4: 'large', 5: 'x-large', 6: 'xx-large' };
  const esc = (t) => t.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
  const safeUrl = (u) => { u = (u || '').trim(); return /^((https?:\/\/|mailto:)[^\s"<>]+|\{\w+\})$/i.test(u) ? u : ''; };
  const parse = (h) => new DOMParser().parseFromString('<body>' + h, 'text/html').body;

  // Reconstruit le HTML : seuls les éléments, styles et liens autorisés passent.
  function clean(root, paste) {
    const walk = (n) => {
      if (n.nodeType === 3) return esc(n.data.replace(/\u200b/g, ''));
      if (n.nodeType !== 1 || DROP.has(n.nodeName.toUpperCase())) return '';
      if (n.dataset && n.dataset.var) return '{' + n.dataset.var.replace(/\W/g, '') + '}';
      const kids = [...n.childNodes].map(walk).join(''); let t = TAGS[n.nodeName];
      if (!t) return kids;
      if (t === 'p' && n.querySelector(BLOCK)) return kids;
      if (t === 'br' || t === 'hr') return '<' + t + '>';
      if (t === 'img') { const s = safeUrl(n.getAttribute('src')); return /^https:/i.test(s) ? '<img src="' + esc(s) + '" alt="' + esc(n.alt || '') + '">' : ''; }
      let a = ''; const st = [];
      for (const k in CSS) { if (paste && ['color', 'background-color', 'font-size'].includes(k)) continue; const v = n.style.getPropertyValue(k); if (v && CSS[k].test(v)) st.push((k === 'text-decoration-line' ? 'text-decoration' : k) + ': ' + v); }
      if (n.nodeName === 'FONT' && !paste) { if (COL.test(n.color || '')) st.push('color: ' + n.color); const z = SIZE[n.size]; if (z && !n.style.fontSize) st.push('font-size: ' + z); }
      if (/^(center|right)$/i.test(n.getAttribute('align') || '')) st.push('text-align: ' + n.getAttribute('align').toLowerCase());
      if (t === 'a') { const u = safeUrl(n.getAttribute('href')); if (!u) return kids; a = ' href="' + esc(u) + '"'; }
      if (st.length) a += ' style="' + esc(st.join('; ')) + '"';
      if (t === 'span' && !a) return kids;
      if (!kids && t !== 'p' && t !== 'li') return '';
      return '<' + t + a + '>' + (kids || '<br>') + '</' + t + '>';
    };
    const h = [...root.childNodes].map(walk).join('').trim(); if (paste) return h;
    // texte resté hors paragraphe : regroupé dans un paragraphe
    let res = '', run = ''; const flush = () => { if (run.replace(/<br>/g, '').trim()) res += '<p>' + run.trim() + '</p>'; run = ''; };
    for (const n of parse(h).childNodes) { const s = n.nodeType === 3 ? esc(n.data) : n.outerHTML; if (n.nodeType === 1 && n.matches(BLOCK)) { flush(); res += s; } else run += s; }
    flush(); return res;
  }

  // Markdown mélangé à du HTML (anciens modèles jfa-go) -> HTML
  function fromMarkdown(src) {
    const out = []; let open = [], para = [], list = null, align = '';
    const inline = (text) => {
      const box = [], put = (h) => '\u0001' + (box.push(h) - 1) + '\u0002';
      const link = (u) => (safeUrl(u) ? '<a href="' + esc(u) + '">' : '<span>');
      let pre = open.map((o) => o.raw).join('');
      let s = text.replace(/`([^`]+)`/g, (_, c) => put('<code>' + esc(c) + '</code>'))
        .replace(/(<a\b[^>]*>)([\s\S]*?)(<\/a>)/gi, (_, a, b, c) => put(a) + b.replace(/https?:\/\/[^\s<]+/g, (u) => put(esc(u))) + put(c))
        .replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, (_, a, u) => put('<img src="' + esc(u) + '" alt="' + esc(a) + '">'))
        .replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_, a, u) => put(link(u)) + a + put('</a>'))
        .replace(/<(\/?)([a-z][a-z0-9]*)\b[^>]*>/gi, (raw, end, tag) => {
          tag = tag.toLowerCase(); if (['br', 'hr', 'img'].includes(tag)) return put('<' + (tag === 'img' ? raw.slice(1) : tag + '>'));
          if (!end) { open.push({ tag, raw }); return put(raw); }
          const i = open.map((o) => o.tag).lastIndexOf(tag); if (i < 0) return '';
          const above = open.slice(i + 1), h = above.map((o) => '</' + o.tag + '>').reverse().join('') + '</' + tag + '>' + above.map((o) => o.raw).join('');
          open.splice(i, 1); return put(h);
        })
        .replace(/https?:\/\/[^\s<\u0001]+[^\s<\u0001.,;:!?)]/g, (u) => put('<a href="' + esc(u) + '">' + esc(u) + '</a>'))
        .replace(/&(?!#?\w+;)/g, '&amp;').replace(/</g, '&lt;')
        .replace(/(\*\*|__)(?=[^\s*_])([^*]*?[^\s*])\1/g, '<strong>$2</strong>')
        .replace(/~~(?=\S)([^~]+)~~/g, '<s>$1</s>')
        .replace(/(^|[^*\w])\*(?=[^\s*])([^*]*[^\s*])\*(?!\*)/g, '$1<em>$2</em>')
        .replace(/(^|[^_\w])_(?=[^\s_])([^_]*[^\s_])_(?![\w_])/g, '$1<em>$2</em>');
      for (let i = 0; i < 3; i++) s = s.replace(/\u0001(\d+)\u0002/g, (_, k) => box[k]);
      return pre + s + open.map((o) => '</' + o.tag + '>').reverse().join('');
    };
    const st = () => (align ? ' style="text-align: ' + align + '"' : '');
    const endPara = () => {
      if (!para.length) return; let t = para.join('\n').trim(); para = []; if (!t) return;
      if (/^(<br\s*\/?>\s*)+$/i.test(t)) { if (out[out.length - 1] !== '<p><br></p>') out.push('<p><br></p>'); return; }
      let lead = false; t = t.replace(/^(\s*<br\s*\/?>)+/i, () => { lead = true; return ''; }).replace(/(<br\s*\/?>\s*)+$/i, (m) => (m.match(/<br/gi).length > 1 ? '\u0003' : ''));
      const tail = t.endsWith('\u0003'); t = t.replace('\u0003', '').trim();
      if (lead && out.length && out[out.length - 1] !== '<p><br></p>') out.push('<p><br></p>');
      const h = inline(t); if (h.replace(/<[^>]*>/g, '').trim() || /<img/.test(h)) out.push('<p' + st() + '>' + h + '</p>');
      if (tail) out.push('<p><br></p>');
    };
    const endList = () => { if (list) { out.push('<' + list.t + '>' + list.i.map((x) => '<li>' + inline(x) + '</li>').join('') + '</' + list.t + '>'); list = null; } };
    const lines = src.replace(/\r/g, '').replace(/<\/?p\b[^>]*>|<\/?div\b[^>]*>/gi, '\n\n').replace(/<\/?center>/gi, (m) => '\n' + m.toLowerCase() + '\n').split('\n');
    let gap = false;
    for (const l of lines) {
      let m; const t = l.trim();
      if (t === '<center>' || t === '</center>') { endPara(); endList(); align = t === '<center>' ? 'center' : ''; continue; }
      if (!t) { endPara(); gap = true; continue; }
      if ((m = t.match(/^(#{1,6})\s+(.+?)\s*#*$/))) { endPara(); endList(); const n = Math.min(3, m[1].length); out.push('<h' + n + st() + '>' + inline(m[2]) + '</h' + n + '>'); }
      else if (/^([-*_])(\s*\1){2,}$/.test(t) && !/^\*{4}$/.test(t)) { endPara(); endList(); out.push('<hr>'); }
      else if ((m = l.match(/^\s*(?:([-*+])|(\d+)[.)])\s+(.*)$/))) { endPara(); const k = m[1] ? 'ul' : 'ol'; if (list && list.t !== k) endList(); list = list || { t: k, i: [] }; list.i.push(m[3]); }
      else if (list && !gap && !/^<br/i.test(t)) list.i[list.i.length - 1] += '\n' + t;
      else { endList(); para.push(t.replace(/^>\s?/, '')); }
      gap = false;
    }
    endPara(); endList();
    return clean(parse(out.join('')));
  }

  const texts = (root) => { const w = document.createTreeWalker(root, 4), a = []; while (w.nextNode()) a.push(w.currentNode); return a; };
  // Retire les styles que le navigateur ajoute seul : l'écran montre exactement ce qui sera envoyé
  const tidy = (root) => root.querySelectorAll('[style]').forEach((e) => { const k = Object.keys(CSS).map((p) => [p, e.style.getPropertyValue(p)]).filter(([p, v]) => v && CSS[p].test(v)); if (k.length === e.style.length) return; e.removeAttribute('style'); k.forEach(([p, v]) => e.style.setProperty(p, v)); });
  return { tidy, clean, parse, fromMarkdown, safeUrl, esc, texts, isEmpty: (h) => !parse(h || '').textContent.trim() };
})();

if (typeof customElements !== 'undefined') {
  const svg = (d) => '<svg width="18" height="18" viewBox="0 0 18 18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="' + d + '"/></svg>';
  const COLORS = [['Rouge', '#e5484d'], ['Orange', '#f08c00'], ['Jaune', '#e0b400'], ['Vert', '#30a46c'], ['Bleu', '#3b9eff'], ['Violet', '#9a6bff'], ['Rose', '#e859a6'], ['Gris', '#9a9a9a']];
  const BTN = [
    [['undo', 'Annuler (Ctrl+Z)', svg('M3 7h8a4 4 0 0 1 0 8H7M6 4 3 7l3 3')], ['redo', 'Rétablir (Ctrl+Y)', svg('M15 7H7a4 4 0 0 0 0 8h4M12 4l3 3-3 3')]],
    [['bold', 'Gras (Ctrl+B)', '<b>G</b>'], ['italic', 'Italique (Ctrl+I)', '<i style="font-family: Georgia, serif">I</i>'], ['underline', 'Souligné (Ctrl+U)', '<u>S</u>'], ['strikeThrough', 'Barré', '<s>ab</s>']],
    [['justifyLeft', 'Aligner à gauche', svg('M2 4h14M2 9h8M2 14h11')], ['justifyCenter', 'Centrer', svg('M2 4h14M5 9h8M3.500 14h11')], ['justifyRight', 'Aligner à droite', svg('M2 4h14M8 9h8M5 14h11')]],
    [['insertUnorderedList', 'Liste à puces', svg('M7 4h9M7 9h9M7 14h9M2.500 4h.01M2.500 9h.01M2.500 14h.01')], ['insertOrderedList', 'Liste numérotée', svg('M8 4h8M8 9h8M8 14h8M2 3l1.500-1v4M2 11h2.500L2 14.500h2.500')]],
  ];
  const STYLE = '.rt{position:relative;margin-top:6px;border:1px solid var(--bd);border-radius:10px;background:var(--bg)}.rt-bar{display:flex;flex-wrap:wrap;gap:4px 10px;padding:8px;border-bottom:1px solid var(--ln);background:var(--pan);border-radius:10px 10px 0 0;position:relative;z-index:2}.rt-g{display:flex;gap:2px;position:relative}'
    + '.app .rt-bar button{min-width:40px;height:40px;padding:0 9px;border:1px solid transparent;border-radius:8px;background:transparent;display:inline-flex;align-items:center;justify-content:center;gap:6px}.app .rt-bar button:hover{background:var(--bg);border-color:var(--ln)}.app .rt-bar button[aria-pressed=true]{background:#9bd8ff;color:#0c2433}.app .rt-bar select{height:40px;padding:0 6px;border-radius:8px;border:1px solid var(--bd);background:var(--bg)}'
    + '.app .rt-bar .rt-var{border-color:var(--bd)}.rt-pop{position:absolute;top:44px;left:0;z-index:6;padding:8px;border:1px solid var(--bd);border-radius:10px;background:var(--bg);display:grid;grid-template-columns:repeat(4,40px);gap:4px}.rt-pop[hidden],.rt-link[hidden]{display:none}.app .rt-pop .rt-auto{grid-column:1/-1}.rt-pop i{width:24px;height:24px;border-radius:50%}'
    + '.rt-link{display:flex;flex-wrap:wrap;gap:8px;align-items:center;width:100%}.app .rt-link input{flex:1 1 220px;height:40px;padding:0 10px;border-radius:8px;border:1px solid var(--bd);background:var(--bg)}.app .rt-link button{border-color:var(--bd)}.rt-err{color:var(--hot);width:100%}.rt-err:empty{display:none}'
    + '.rt-ed{min-height:260px;max-height:55vh;overflow-y:auto;padding:14px 16px;border-radius:0 0 10px 10px;overflow-wrap:anywhere}.rt-ed[data-empty]::before{content:"Écris ton message ici…";color:var(--mut);float:left;height:0;pointer-events:none}'
    + '.app .rt-c p{margin:0 0 .6em}.app .rt-c h1{font-size:28px;margin:.3em 0}.app .rt-c h2{font-size:23px;margin:.3em 0}.app .rt-c h3{font-size:19px;margin:.3em 0}.app .rt-c ul,.app .rt-c ol{margin:0 0 .6em;padding-left:26px}.rt-c a{overflow-wrap:anywhere}.rt-chip{background:#0a55b8;color:#fff;border-radius:6px;padding:1px 7px;font-size:inherit;font-weight:inherit;font-style:inherit;white-space:nowrap;cursor:pointer}.rt-chip::selection{background:transparent;color:#fff}.rt-chip.rt-on{outline:3px solid #f08c00;outline-offset:1px}.rt-chip.rt-bad{background:#b3261e}'
    + '.rt-vp{position:absolute;z-index:7;width:min(330px,calc(100% - 16px));padding:12px;border:1px solid var(--bd);border-radius:10px;background:var(--bg);box-shadow:0 8px 24px rgba(0,0,0,.35);display:grid;gap:10px}.rt-vp[hidden]{display:none}.app .rt-vp select,.app .rt-vp button{width:100%;height:42px;padding:0 10px;border-radius:8px;border:1px solid var(--bd);background:var(--pan)}.rt-vp p{margin:0;font-size:.9em}.rt-vp .rt-no{color:var(--hot)}.rt-vp .rt-no:empty{display:none}'
    + 'rich-text{display:block}';
  document.head.append(Object.assign(document.createElement('style'), { textContent: STYLE }));

  customElements.define('rich-text', class extends HTMLElement {
    constructor() { super(); this._v = ''; }
    static get observedAttributes() { return ['vars']; }
    attributeChangedCallback() { if (this.ed) this.menu(); }
    label(k) { return typeof VN === 'undefined' || !VN[k] ? '' : VN[k][0]; }
    // Variables : [clé, libellé, groupe]. Groupe 0 : propres à ce message ; 1 : disponibles partout ; 2 : réservées à d'autres messages.
    options(first) { const G = ['Pour ce message', 'Disponibles partout', 'Réservées à d\'autres messages']; return '<option value="">' + first + '</option>' + G.map((n, g) => { const l = this.list.filter((v) => (v[2] || 0) === g); return l.length ? `<optgroup label="${RT.esc(n)}">` + l.map(([k, t]) => `<option value="${k}"${g === 2 ? ' disabled' : ''}>${RT.esc(t)}</option>`).join('') + '</optgroup>' : ''; }).join(''); }
    menu() { this.list = JSON.parse(this.getAttribute('vars') || '[]'); this.querySelector('.rt-vg').innerHTML = this.list.length ? '<select data-s="var" aria-label="Insérer une variable">' + this.options('+ Insérer une variable…') + '</select>' : ''; this.vp.querySelector('select').innerHTML = this.options('Remplacer par…'); this.lock(); }
    known(k) { return this.list.some((v) => v[0] === k && v[2] !== 2); }
    lock() { this.ed.querySelectorAll('[data-var]').forEach((c) => { if (c.contentEditable !== 'false') c.contentEditable = 'false'; c.title = 'Clique pour remplacer ou supprimer'; c.classList.toggle('rt-bad', !this.known(c.dataset.var)); }); }
    addVar(k) { this.focusBack(); this.busy = true; this.keys = [k]; document.execCommand('insertText', false, '\ue000\u200b'); this.busy = false; this.unmask(); this.emit(); this.sync(); }
    // Le navigateur ne met pas en forme un élément verrouillé : le temps d'une commande, chaque variable devient un caractère ordinaire
    mask() { this.keys = []; this.ed.querySelectorAll('[data-var]').forEach((c) => { c.replaceWith(String.fromCharCode(0xe000 + this.keys.push(c.dataset.var) - 1)); }); }
    unmask() {
      const m = this.mark(); let hit = false;
      for (const n of RT.texts(this.ed)) { const p = n.data.split(/([\ue000-\uf8ff])/); if (p.length < 2) continue; const f = document.createDocumentFragment(); p.forEach((x, i) => { const k = i % 2 && this.keys[x.charCodeAt(0) - 0xe000]; if (k) f.append(this.chip(k)); else if (x) f.append(x); }); n.replaceWith(f); hit = true; }
      if (hit && m) this.place(m);
    }
    raw(fn) { const m = this.mark(), on = m && this.leaves().length && this.ed.querySelector('[data-var]'); if (on) { this.mask(); this.place(m); } this.busy = true; try { fn(); } finally { this.busy = false; if (on) this.unmask(); } }
    // Annuler et rétablir : chaque état est gardé avec la place du curseur ; une frappe continue compte pour un seul
    keep(h, typing) { const x = { h, m: this.mark() }, now = Date.now(); if (this.hist[this.at].h === h) { this.hist[this.at].m = x.m || this.hist[this.at].m; return; } this.hist.length = this.at + 1; if (typing && this.typed && now - this.typed < 1000 && this.at) this.hist[this.at] = x; else { this.hist.push(x); if (this.hist.length > 200) this.hist.shift(); this.at = this.hist.length - 1; } this.typed = typing ? now : 0; }
    step(d) { const x = this.hist[this.at + d]; if (!x) return; this.at += d; this.typed = 0; this.unpick(); this.fill(x.h); this.ed.focus({ preventScroll: true }); if (x.m) this.place(x.m); else { getSelection().selectAllChildren(this.ed); getSelection().collapseToEnd(); } this.emit(); this.sync(); }
    // Remplace la variable sélectionnée sur place : le gras, la couleur ou le lien autour sont gardés
    swap(k) { const c = this.ed.querySelector('.rt-on'); if (!c) return; c.dataset.var = k; c.textContent = this.label(k); this.unpick(); this.emit(); this.focusBack(); this.aside(c, false); }
    // Le curseur ne reste jamais dans une variable : ce qui y serait écrit serait perdu
    aside(c, before) { const p = c.parentNode, i = [...p.childNodes].indexOf(c) + (before ? 0 : 1); getSelection().collapse(p, i); this.range = getSelection().getRangeAt(0).cloneRange(); }
    outside() { const s = getSelection(), n = s.isCollapsed && s.anchorNode, c = n && this.ed.contains(n) && (n.nodeType === 1 ? n : n.parentElement).closest('[data-var]'); if (c) this.aside(c, !s.anchorOffset); }
    // Effacer un passage, ou rejoindre deux lignes, quand le message contient des variables
    erase(way) { const s = getSelection(), m = this.mark(); if (!m || !this.ed.querySelector('[data-var]')) return false; if (s.isCollapsed) { const l = this.leaves()[m[0].i]; if (!l) return false; const e = document.createRange(); e.selectNodeContents(l); if (way < 0) e.setEnd(s.anchorNode, s.anchorOffset); else e.setStart(s.anchorNode, s.anchorOffset); if (e.toString().replace(/\u200b/g, '') || e.cloneContents().querySelector('br,[data-var]')) return false; } this.unpick(); this.raw(() => document.execCommand(way < 0 ? 'delete' : 'forwardDelete')); this.emit(); this.sync(); return true; }
    // Clic sur une variable : elle est sélectionnée, donc Suppr l'efface et la frappe la remplace ; un petit menu propose le reste.
    pick(c) {
      this.unpick(); this.ed.focus({ preventScroll: true }); const r = document.createRange(), s = getSelection(); r.selectNode(c); s.removeAllRanges(); s.addRange(r); this.range = r.cloneRange(); c.classList.add('rt-on');
      const v = this.vp, a = this.firstElementChild.getBoundingClientRect(), b = c.getBoundingClientRect(); v.querySelector('.rt-no').textContent = this.known(c.dataset.var) ? '' : 'Cette variable n\'est pas remplie dans ce message : remplace-la ou supprime-la.'; v.querySelector('select').value = '';
      v.hidden = false; v.style.top = (b.bottom - a.top + 6) + 'px'; v.style.left = Math.max(8, Math.min(b.left - a.left, a.width - v.offsetWidth - 8)) + 'px'; v.scrollIntoView({ block: 'nearest' });
    }
    unpick() { this.vp.hidden = true; this.ed.querySelectorAll('.rt-on').forEach((c) => c.classList.remove('rt-on')); }
    // Variable collée au curseur, avant (-1) ou après (1) ; les marques invisibles sont ignorées
    beside(way) {
      const s = getSelection(); if (!s.rangeCount || !s.isCollapsed || !this.ed.contains(s.anchorNode)) return null; let n = s.anchorNode, o = s.anchorOffset; const blank = (t) => !t.replace(/\u200b/g, ''), side = (x) => { for (;;) { const y = way < 0 ? x.previousSibling : x.nextSibling; if (y || !x.parentNode.matches('span,strong,em,u,s,a,b,i,font,strike,code')) return y; x = x.parentNode; } };
      if (n.nodeType === 3) { if (!blank(way < 0 ? n.data.slice(0, o) : n.data.slice(o))) return null; } else { const k = n.childNodes[way < 0 ? o - 1 : o]; if (!k) return null; n = k; if (n.nodeType === 1) return n.dataset.var ? n : null; if (!blank(n.data)) return null; }
      for (let x = side(n); x; x = side(x)) { if (x.nodeType === 1) return x.dataset.var ? x : null; if (!blank(x.data)) return null; } return null;
    }
    // Une action ne fait jamais sauter le texte : la position est remise, puis la ligne du curseur est montrée si elle est cachée
    steady(fn) {
      let o = this.parentElement; while (o && !(/auto|scroll/.test(getComputedStyle(o).overflowY) && o.scrollHeight > o.clientHeight)) o = o.parentElement;
      const e = this.ed, y = e.scrollTop, p = o && o.scrollTop; fn(); e.scrollTop = y; if (o) o.scrollTop = p;
      const c = document.activeElement === e && this.caret(); if (!c) return; const a = e.getBoundingClientRect(), m = 8;
      if (c.bottom + m > a.bottom) e.scrollTop += c.bottom + m - a.bottom; else if (c.top - m < a.top) e.scrollTop += c.top - m - a.top;
      const d = this.caret(); if (o && d && d.bottom + m > innerHeight) o.scrollTop += d.bottom + m - innerHeight; else if (o && d && d.top - m < 0) o.scrollTop += d.top - m;
    }
    caret() {
      const s = getSelection(); if (!s.rangeCount || !this.ed.contains(s.focusNode)) return null; const n = s.focusNode, i = s.focusOffset, g = document.createRange(); g.setStart(n, i); const l = g.getClientRects(); if (l.length) return l[l.length - 1];
      const k = n.nodeType === 1 && (n.childNodes[i] || n.childNodes[i - 1]); if (k && k.nodeType === 1) return k.getBoundingClientRect(); if (k) { g.selectNodeContents(k); return g.getBoundingClientRect(); } return (n.nodeType === 1 ? n : n.parentElement).getBoundingClientRect();
    }
    // Entrée : le navigateur se trompe autour d'un élément verrouillé. Une variable sélectionnée est gardée, la suite va à la ligne.
    enter(soft) { if (!this.ed.querySelector('.rt-on')) this.focusBack(); else getSelection().collapseToEnd(); this.unpick(); this.raw(() => document.execCommand(soft ? 'insertLineBreak' : 'insertParagraph')); this.emit(); this.sync(); }
    drop(c) { const r = document.createRange(), s = getSelection(); r.selectNode(c); s.removeAllRanges(); s.addRange(r); this.range = r.cloneRange(); this.unpick(); this.cmd('delete'); }
    get value() { return this._v; }
    set value(v) { v = String(v ?? ''); if (this.ed && v === this._v) return; this._v = v; if (this.ed) this.load(); }
    connectedCallback() {
      if (this.ed) return; const mk = ([c, n, h]) => `<button type="button" data-c="${c}" title="${n}" aria-label="${n}">${h}</button>`, g = (h) => `<div class="rt-g">${h}</div>`;
      this.innerHTML = `<div class="rt"><div class="rt-bar" role="toolbar" aria-label="Mise en forme">${g(BTN[0].map(mk).join(''))}`
        + g('<select data-s="formatBlock" aria-label="Style" title="Style"><option value="p">Texte normal</option><option value="h1">Titre 1</option><option value="h2">Titre 2</option><option value="h3">Titre 3</option></select>')
        + g('<select data-s="fontSize" aria-label="Taille du texte" title="Taille du texte"><option value="" hidden>Taille</option><option value="2">Petit</option><option value="3">Normal</option><option value="4">Grand</option><option value="5">Très grand</option></select>')
        + g(BTN[1].map(mk).join('') + '<button type="button" data-x="color" aria-expanded="false" title="Couleur du texte" aria-label="Couleur du texte"><span style="border-bottom: 4px solid #e5484d; line-height: 1.1">A</span></button><div class="rt-pop" hidden>' + COLORS.map(([n, c]) => `<button type="button" data-col="${c}" title="${n}" aria-label="${n}"><i style="background: ${c}"></i></button>`).join('') + '<button type="button" class="rt-auto" data-col="">Couleur automatique</button></div>')
        + g(BTN[2].map(mk).join('')) + g(BTN[3].map(mk).join(''))
        + g(`<button type="button" data-x="link" aria-expanded="false" title="Lien" aria-label="Lien">${svg('M7.500 10.500l3-3M8 5l1.500-1.500a3.200 3.200 0 0 1 4.500 4.500L12.500 9.500M10 13l-1.500 1.500A3.200 3.200 0 0 1 4 10l1.500-1.500')}</button>` + mk(['insertHorizontalRule', 'Ligne de séparation', svg('M2 9h14')]) + `<button type="button" data-x="clear" title="Effacer la mise en forme" aria-label="Effacer la mise en forme">${svg('M4 3h10M9 3 7.500 11M3 15l12-3')}</button>`)
        + '<div class="rt-g rt-vg"></div>'
        + '<div class="rt-link" hidden><input type="text" inputmode="url" aria-label="Adresse du lien" placeholder="https://exemple.fr"><button type="button" data-x="linkok">Ajouter le lien</button><button type="button" data-x="unlink">Retirer le lien</button><span class="rt-err" role="alert"></span></div>'
        + '</div><div class="rt-ed rt-c" contenteditable="true" role="textbox" aria-multiline="true" spellcheck="true" lang="fr"></div><div class="rt-vp" role="group" aria-label="Variable" hidden><p class="rt-no" role="alert"></p><select aria-label="Remplacer par une autre variable"></select><button type="button">Supprimer</button><p>Tu peux aussi écrire directement ton texte à sa place.</p></div></div>';
      this.ed = this.querySelector('.rt-ed'); this.bar = this.querySelector('.rt-bar'); this.pop = this.querySelector('.rt-pop'); this.lk = this.querySelector('.rt-link'); this.vp = this.querySelector('.rt-vp'); this.ed.setAttribute('aria-label', this.getAttribute('aria-label') || 'Message');
      this.bar.addEventListener('mousedown', (e) => { if (e.target.closest('button')) e.preventDefault(); });
      this.bar.addEventListener('click', (e) => { const b = e.target.closest('button'); if (b) this.steady(() => this.press(b)); });
      this.bar.addEventListener('input', (e) => e.stopPropagation());
      this.bar.addEventListener('change', (e) => { e.stopPropagation(); const s = e.target; this.steady(() => { if (s.dataset.s === 'formatBlock') this.block(s.value); if (s.dataset.s === 'var' && s.value) { const k = s.value; s.value = ''; this.addVar(k); } if (s.dataset.s === 'fontSize') { this.line('fontSize', s.value); } }); });
      this.lk.querySelector('input').addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); this.addLink(); } });
      this.ed.addEventListener('input', (e) => { if (this.busy) return; this.unpick(); this.outside(); this.emit(/^(insertText|insertCompositionText|deleteContent)/.test(e.inputType)); });
      this.ed.addEventListener('beforeinput', (e) => { if (/^insert(Paragraph|LineBreak)$/.test(e.inputType) && !this.busy && this.ed.querySelector('[data-var]')) { e.preventDefault(); this.steady(() => this.enter(e.inputType === 'insertLineBreak')); } else if (/^deleteContent(Backward|Forward)$/.test(e.inputType) && !this.busy) { let done; this.steady(() => { done = this.erase(e.inputType.endsWith('Forward') ? 1 : -1); }); if (done) e.preventDefault(); } });
      this.ed.addEventListener('beforeinput', (e) => { if (/^history/.test(e.inputType)) { e.preventDefault(); this.steady(() => this.step(e.inputType === 'historyUndo' ? -1 : 1)); } });
      this.ed.addEventListener('keydown', (e) => { const k = e.key.toLowerCase(); if ((e.ctrlKey || e.metaKey) && !e.altKey && (k === 'z' || k === 'y')) { e.preventDefault(); this.steady(() => this.step(k === 'y' || e.shiftKey ? 1 : -1)); } });
      this.ed.addEventListener('click', (e) => { const c = e.target.closest('[data-var]'); if (c) this.pick(c); });
      this.ed.addEventListener('scroll', () => this.unpick());
      this.ed.addEventListener('keydown', (e) => { const w = e.key === 'Backspace' ? -1 : e.key === 'Delete' ? 1 : 0, c = w && this.beside(w); if (c) { e.preventDefault(); this.steady(() => this.drop(c)); } else if (/^(Arrow|Home|End|Tab)/.test(e.key)) this.unpick(); });
      this.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !this.vp.hidden) { e.preventDefault(); e.stopPropagation(); this.unpick(); this.focusBack(); } });
      this.vp.addEventListener('mousedown', (e) => { if (!e.target.closest('select')) e.preventDefault(); });
      this.vp.addEventListener('input', (e) => e.stopPropagation());
      this.vp.addEventListener('change', (e) => { e.stopPropagation(); const k = e.target.value; if (k) this.steady(() => this.swap(k)); });
      this.vp.querySelector('button').addEventListener('click', () => this.steady(() => { this.unpick(); this.cmd('delete'); }));
      this._out = (e) => { if (!this.vp.contains(e.target)) this.unpick(); }; document.addEventListener('mousedown', this._out);
      this.ed.addEventListener('paste', (e) => { e.preventDefault(); const d = e.clipboardData, h = d.getData('text/html'), t = d.getData('text/plain'); this.busy = true; this.keys = []; const x = (h ? RT.clean(RT.parse(h), true) : t.split(/\r?\n/).map(RT.esc).join('<br>')).replace(/\{(\w+)\}(?![^<]*>)/g, (s, k) => (this.label(k) ? String.fromCharCode(0xe000 + this.keys.push(k) - 1) : s)); document.execCommand('insertHTML', false, x); this.busy = false; this.unmask(); this.emit(); this.steady(() => {}); });
      this.ed.addEventListener('drop', (e) => e.preventDefault());
      this._sel = () => { const s = getSelection(); if (s.rangeCount && this.ed.contains(s.anchorNode)) { this.range = s.getRangeAt(0).cloneRange(); this.sync(); } };
      document.addEventListener('selectionchange', this._sel); this.menu(); this.load();
    }
    disconnectedCallback() { document.removeEventListener('mousedown', this._out); document.removeEventListener('selectionchange', this._sel); }
    fill(h) { this.ed.innerHTML = h || '<p><br></p>'; this.chips(); this.lock(); this.empty(); }
    load() { this.fill(RT.clean(RT.parse(this._v))); this.range = null; this.hist = [{ h: RT.clean(this.ed), m: null }]; this.at = 0; this.typed = 0; }
    chips() {
      for (const n of RT.texts(this.ed)) { if (n.parentNode.dataset.var) continue; const p = n.data.split(/\{(\w+)\}/); if (p.length < 2) continue; const f = document.createDocumentFragment(); p.forEach((t, i) => { if (i % 2) f.append(this.label(t) ? this.chip(t) : '{' + t + '}'); else if (t) f.append(t); }); n.replaceWith(f); }
    }
    chip(k = 'username') { const c = document.createElement('span'); c.dataset.var = k; c.className = 'rt-chip'; c.contentEditable = 'false'; c.textContent = this.label(k); return c; }
    empty() { this.ed.toggleAttribute('data-empty', !this.ed.textContent.trim() && !this.ed.querySelector('li,hr,img,h1,h2,h3')); }
    emit(typing) { RT.tidy(this.ed); this.lock(); this.empty(); const h = RT.clean(this.ed); this.keep(h, typing); this._v = RT.isEmpty(h) ? '' : h; this.dispatchEvent(new Event('change')); }
    focusBack() { const s = getSelection(); if (s.rangeCount && this.ed.contains(s.anchorNode)) { if (document.activeElement === this.ed) return; this.range = s.getRangeAt(0).cloneRange(); } this.ed.focus({ preventScroll: true }); if (this.range) { s.removeAllRanges(); s.addRange(this.range); } else { s.selectAllChildren(this.ed); s.collapseToEnd(); } }
    cmd(c, v, css) {
      if (c === 'undo' || c === 'redo') return this.step(c === 'undo' ? -1 : 1);
      this.focusBack(); const go = () => { document.execCommand('defaultParagraphSeparator', false, 'p'); document.execCommand('styleWithCSS', false, !!css); document.execCommand(c, false, v); };
      if (!/^(delete|insertHTML)$/.test(c) && (c === 'formatBlock' || !getSelection().isCollapsed)) this.raw(go); else { this.busy = true; go(); this.busy = false; } this.emit(); this.sync();
    }
    // Paragraphes touchés par la sélection, et position du curseur mémorisée par paragraphe
    leaves() { return [...this.ed.querySelectorAll('p,h1,h2,h3,li')].filter((e) => !e.querySelector('p,h1,h2,h3,li')); }
    picked() { const r = getSelection().getRangeAt(0), all = this.leaves(), a = all.filter((e) => r.intersectsNode(e)); if (r.collapsed || a.length < 2) return a.slice(0, 1); return a.filter((e) => { const t = document.createRange(); t.selectNodeContents(e); return !(r.compareBoundaryPoints(Range.END_TO_START, t) >= 0 && e.textContent) && !(r.compareBoundaryPoints(Range.START_TO_END, t) <= 0 && e.textContent); }); }
    mark() { const s = getSelection(); if (!s.rangeCount || !this.ed.contains(s.anchorNode)) return null; const size = (t) => { const f = t.cloneContents(); f.querySelectorAll('[data-var],br').forEach((c) => c.replaceWith('.')); return f.textContent.replace(/\u200b/g, '').length; }, r = getSelection().getRangeAt(0), all = this.leaves(), at = (n, o) => { const i = all.findIndex((e) => e === n || e.contains(n)); if (i < 0) return n === this.ed && o ? { i: all.length - 1, o: 1e9 } : { i: 0, o: 0 }; const t = document.createRange(); t.selectNodeContents(all[i]); t.setEnd(n, o); return { i, o: size(t) }; }; return [at(r.startContainer, r.startOffset), at(r.endContainer, r.endOffset)]; }
    place(m) {
      const all = this.leaves(), find = ({ i, o }) => {
        const e = all[Math.min(i, all.length - 1)], w = document.createTreeWalker(e, 5); let end = [e, 0];
        for (let n = w.nextNode(); n; n = w.nextNode()) {
          if (n.nodeType === 1) { if (!n.dataset.var && n.nodeName !== 'BR') continue; const p = n.parentNode, k = [...p.childNodes].indexOf(n); if (o < 1) return [p, k]; o--; end = [p, k + 1]; continue; }
          if (n.parentNode.dataset.var) continue; const z = n.data.replace(/\u200b/g, '').length;
          if (o <= z) { let k = 0; for (let q = o; k < n.length && (q || n.data[k] === '\u200b'); k++) if (n.data[k] !== '\u200b') q--; return [n, k]; } o -= z; end = [n, n.length];
        }
        return end;
      };
      if (!all.length) return; const [a, b] = m.map(find), s = getSelection(); s.setBaseAndExtent(a[0], a[1], b[0], b[1]); this.range = s.getRangeAt(0).cloneRange();
    }
    // Style de paragraphe : chaque ligne sélectionnée le prend, et il remplace une taille choisie avant
    block(v) {
      this.focusBack(); if (!this.picked().length) return this.cmd('formatBlock', v); this.raw(() => this.blocks(v)); this.emit(); this.sync();
    }
    blocks(v) {
      if (getSelection().isCollapsed) document.execCommand('removeFormat');
      const n = this.picked().length, m = this.mark(), first = this.leaves().indexOf(this.picked()[0]);
      for (let i = first; i < first + n; i++) { const e = this.leaves()[i]; if (!e) break; getSelection().collapse(e, 0); document.execCommand('formatBlock', false, v); const x = this.leaves()[i]; if (x) x.querySelectorAll('[style*="font-size"],font[size]').forEach((q) => { q.style.removeProperty('font-size'); q.removeAttribute('size'); }); }
      this.place(m);
    }
    // Sans sélection : taille et couleur s'appliquent à toute la ligne
    whole(fn) { this.focusBack(); const e = getSelection().isCollapsed && this.picked()[0]; if (!e || !e.textContent) return fn(); const m = this.mark(); getSelection().selectAllChildren(e); fn(); this.place(m); this.sync(); }
    line(c, v) { this.whole(() => this.cmd(c, v, true)); }
    // Sans sélection : gras, italique, souligné, barré s'appliquent au mot sous le curseur, sinon à la suite de la frappe
    word(fn) {
      this.focusBack(); const s = getSelection(), n = s.anchorNode, o = s.anchorOffset, L = /[\p{L}\p{N}'’-]/u; if (!s.isCollapsed || n.nodeType !== 3 || !L.test(n.data[o - 1] || '') || !L.test(n.data[o] || '')) return fn();
      let a = o, b = o; while (a && L.test(n.data[a - 1])) a--; while (b < n.length && L.test(n.data[b])) b++; const m = this.mark(); s.setBaseAndExtent(n, a, n, b); fn(); this.place(m); this.sync();
    }
    show(box, btn, on) { box.hidden = !on; btn.setAttribute('aria-expanded', on); }
    press(b) {
      const { c, x, col } = b.dataset, cb = this.bar.querySelector('[data-x=color]'), lb = this.bar.querySelector('[data-x=link]');
      if (x !== 'color') this.show(this.pop, cb, false);
      if (c) { if (/^(bold|italic|underline|strikeThrough)$/.test(c)) return this.word(() => this.cmd(c)); return this.cmd(c); }
      if (col !== undefined) { this.line('foreColor', col || '#010203'); if (!col) { this.ed.querySelectorAll('[style*="color"]').forEach((e) => { if (e.style.color === 'rgb(1, 2, 3)') e.style.removeProperty('color'); }); this.emit(); } return; }
      if (x === 'color') return this.show(this.pop, cb, this.pop.hidden);
      if (x === 'clear') { this.whole(() => this.cmd('removeFormat')); return this.block('p'); }
      if (x === 'link') { const on = this.lk.hidden; this.show(this.lk, lb, on); if (on) { const a = this.anchor(), i = this.lk.querySelector('input'); i.value = a ? a.getAttribute('href') : ''; this.lk.querySelector('.rt-err').textContent = ''; i.focus(); } return; }
      if (x === 'linkok') return this.addLink();
      if (x === 'unlink') { const a = this.anchor(); if (a) { this.range = document.createRange(); this.range.selectNodeContents(a); this.cmd('unlink'); } this.show(this.lk, lb, false); }
    }
    anchor() { let n = this.range && this.range.startContainer; n = n && (n.nodeType === 1 ? n : n.parentElement); const a = n && n.closest('a'); return a && this.ed.contains(a) ? a : null; }
    addLink() {
      let u = this.lk.querySelector('input').value.trim(); if (/^[^\s@/:]+@[^\s@/]+\.[^\s@/]+$/.test(u)) u = 'mailto:' + u; else if (u && !/^[a-z][a-z0-9+.-]*:/i.test(u)) u = 'https://' + u;
      if (!RT.safeUrl(u)) { this.lk.querySelector('.rt-err').textContent = 'Écris une adresse web ou une adresse e-mail valide.'; return; }
      const a = this.anchor(); if (a && this.range.collapsed) { a.setAttribute('href', u); this.focusBack(); this.emit(); }
      else if (!this.range || this.range.collapsed) this.cmd('insertHTML', '<a href="' + RT.esc(u) + '">' + RT.esc(u.replace(/^mailto:/, '')) + '</a>'); else this.cmd('createLink', u);
      this.show(this.lk, this.bar.querySelector('[data-x=link]'), false);
    }
    sync() {
      this.bar.querySelectorAll('[data-c]').forEach((b) => { if (/^(bold|italic|underline|strike|justify|insert(Un)?[oO]rdered)/.test(b.dataset.c)) b.setAttribute('aria-pressed', document.queryCommandState(b.dataset.c)); });
      const f = (document.queryCommandValue('formatBlock') || 'p').toLowerCase(); this.bar.querySelector('[data-s=formatBlock]').value = /^h[123]$/.test(f) ? f : 'p';
      const z = document.queryCommandValue('fontSize'); this.bar.querySelector('[data-s=fontSize]').value = /^h[123]$/.test(f) ? '' : ['2', '3', '4', '5'].includes(z) ? z : '';
    }
  });

}
