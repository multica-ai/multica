// Guest-side extraction script, injected into the preview webview.
//
// Plain JavaScript on purpose: it runs inside an untrusted page, so it cannot
// import anything. The budgets and attribute allow-list below mirror
// grab-types.ts; the main process re-validates every payload regardless of
// what this script claims.
//
// The script installs `window.__multicaGrab` with:
//   arm()    — hover highlight, click selects, Esc exits
//   disarm() — remove overlay and listeners
// and reports back by logging one line prefixed with GRAB_REPORT_PREFIX. The
// <webview> forwards that console line to the embedding renderer as a DOM
// event. The page and the renderer cannot share objects, so the console is the
// channel, and the page never holds a reference to anything of ours.

/** Marks a console line as a grab report. Kept short and unmistakable. */
export const GRAB_REPORT_PREFIX = "__multica_grab__:";

export const GRAB_GUEST_SCRIPT = String.raw`
(function () {
  if (window.__multicaGrab) return;

  var BUDGET = {
    textSnippet: 200,
    nearbyEntry: 200,
    nearbyEntries: 10,
    htmlSnippet: 4096,
    ancestorEntries: 12,
    ancestorEntry: 200,
    selector: 700,
    sourceFile: 500,
    reactComponents: 500
  };

  var SAFE_ATTRS = {
    id: 1, class: 1, name: 1, type: 1, role: 1, href: 1, src: 1, alt: 1,
    title: 1, placeholder: 1, for: 1, action: 1, method: 1
  };

  var SECRET_PATTERNS = [
    'access_token', 'auth_token', 'api_key', 'apikey', 'client_secret',
    'oauth_state', 'x-amz-', 'session_id', 'sessionid', 'csrf', 'secret',
    'password', 'passwd', 'token'
  ];

  var STYLE_PROPS = [
    'display', 'position', 'width', 'height', 'margin', 'padding', 'color',
    'backgroundColor', 'border', 'borderRadius', 'fontFamily', 'fontSize',
    'fontWeight', 'lineHeight', 'textAlign', 'zIndex'
  ];

  var SKIP_REACT_NAME = /^(Fragment|Root|Routes|Route|Outlet|Provider|Consumer|Profiler|Suspense)$|(?:Boundary|Router|Provider|Consumer|Context|Wrapper)$|^(Inner|Outer|Client|Server|RSC|Dev|React|Hot)/;

  function clamp(value, max) {
    var str = value == null ? '' : String(value);
    return str.length <= max ? str : str.slice(0, max);
  }

  function containsSecret(value) {
    var lower = String(value).toLowerCase();
    for (var i = 0; i < SECRET_PATTERNS.length; i++) {
      if (lower.indexOf(SECRET_PATTERNS[i]) !== -1) return true;
    }
    return false;
  }

  function sanitizeUrl(raw) {
    try {
      var url = new URL(raw);
      if (url.protocol !== 'http:' && url.protocol !== 'https:' && url.protocol !== 'file:') {
        return url.protocol === 'about:' && url.href === 'about:blank' ? 'about:blank' : '';
      }
      url.search = '';
      url.hash = '';
      return url.toString();
    } catch (e) {
      return '';
    }
  }

  function report(message) {
    try {
      console.log('${GRAB_REPORT_PREFIX}' + JSON.stringify(message));
    } catch (e) { /* a report that cannot be serialized is dropped */ }
  }

  // --- selector & path ---------------------------------------------------

  function segmentFor(el) {
    var tag = el.tagName.toLowerCase();
    if (el.id && /^[A-Za-z][\w-]*$/.test(el.id)) return tag + '#' + el.id;
    var parent = el.parentElement;
    if (!parent) return tag;
    var same = 0;
    var index = 0;
    for (var i = 0; i < parent.children.length; i++) {
      if (parent.children[i].tagName === el.tagName) {
        same++;
        if (parent.children[i] === el) index = same;
      }
    }
    return same > 1 ? tag + ':nth-of-type(' + index + ')' : tag;
  }

  function buildSelector(el) {
    var parts = [];
    var current = el;
    while (current && current.nodeType === 1 && current !== document.documentElement) {
      var segment = segmentFor(current);
      parts.unshift(segment);
      if (segment.indexOf('#') !== -1) break;
      current = current.parentElement;
    }
    return clamp(parts.join(' > '), BUDGET.selector);
  }

  function ancestorPath(el) {
    var parts = [];
    var current = el;
    while (current && current.nodeType === 1 && parts.length < BUDGET.ancestorEntries) {
      parts.unshift(clamp(segmentFor(current), BUDGET.ancestorEntry));
      current = current.parentElement;
    }
    return parts;
  }

  // --- element data -------------------------------------------------------

  function textSnippet(el) {
    var text = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
    return clamp(text, BUDGET.textSnippet);
  }

  function htmlSnippet(el) {
    var html = '';
    try { html = el.outerHTML || ''; } catch (e) { html = ''; }
    return clamp(html, BUDGET.htmlSnippet);
  }

  function safeAttributes(el) {
    var out = {};
    var attrs = el.attributes;
    if (!attrs) return out;
    for (var i = 0; i < attrs.length; i++) {
      var name = attrs[i].name.toLowerCase();
      if (!SAFE_ATTRS[name] && name.indexOf('aria-') !== 0) continue;
      var value = clamp(attrs[i].value, 500);
      if (name === 'href' || name === 'src' || name === 'action') {
        out[name] = sanitizeUrl(value);
      } else if (containsSecret(value)) {
        out[name] = '[redacted]';
      } else {
        out[name] = value;
      }
    }
    return out;
  }

  function accessibility(el) {
    var role = el.getAttribute('role');
    var ariaLabel = el.getAttribute('aria-label');
    var labelledBy = el.getAttribute('aria-labelledby');
    var name = ariaLabel;
    if (!name && labelledBy) {
      var ref = document.getElementById(labelledBy.split(/\s+/)[0]);
      if (ref) name = (ref.innerText || ref.textContent || '').trim();
    }
    if (!name) name = el.getAttribute('alt') || el.getAttribute('title') || null;
    return {
      role: role ? clamp(role, 100) : null,
      accessibleName: name ? clamp(name, 300) : null,
      ariaLabel: ariaLabel ? clamp(ariaLabel, 300) : null,
      ariaLabelledBy: labelledBy ? clamp(labelledBy, 300) : null
    };
  }

  function styleSubset(el) {
    var computed = window.getComputedStyle(el);
    var out = {};
    for (var i = 0; i < STYLE_PROPS.length; i++) {
      var prop = STYLE_PROPS[i];
      out[prop] = clamp(computed[prop] || '', 200);
    }
    return out;
  }

  function nearbyText(el) {
    var parent = el.parentElement;
    if (!parent) return [];
    var out = [];
    var children = parent.children;
    for (var i = 0; i < children.length && out.length < BUDGET.nearbyEntries; i++) {
      if (children[i] === el) continue;
      var text = (children[i].innerText || children[i].textContent || '').replace(/\s+/g, ' ').trim();
      if (text) out.push(clamp(text, BUDGET.nearbyEntry));
    }
    return out;
  }

  // --- React dev internals ------------------------------------------------
  // Best effort: production builds ship neither fiber keys nor _debugSource,
  // and both are simply absent. Any throw becomes null, never an error.

  function fiberOf(el) {
    var keys = Object.keys(el);
    for (var i = 0; i < keys.length; i++) {
      if (keys[i].indexOf('__reactFiber$') === 0 || keys[i].indexOf('__reactInternalInstance$') === 0) {
        try { return el[keys[i]] || null; } catch (e) { return null; }
      }
    }
    return null;
  }

  function componentName(fiber) {
    if (!fiber) return null;
    var type = fiber.type || fiber.elementType;
    if (!type || typeof type === 'string') return null;
    if (type.displayName || type.name) return type.displayName || type.name;
    if (type.render && (type.render.displayName || type.render.name)) {
      return type.render.displayName || type.render.name;
    }
    return null;
  }

  function cleanSourcePath(path) {
    return String(path)
      .replace(/[?#].*$/, '')
      .replace(/^turbopack:\/\/\/\[project\]\//, '')
      .replace(/^webpack-internal:\/\/\/\.?\//, '')
      .replace(/^webpack-internal:\/\/\//, '')
      .replace(/^webpack:\/\/\/\.?\//, '')
      .replace(/^webpack:\/\//, '')
      .replace(/^turbopack:\/\/\//, '')
      .replace(/^https?:\/\/[^/]+\//, '')
      .replace(/^file:\/\/\//, '/')
      .replace(/^\([^)]+\)\/\.\//, '')
      .replace(/^\.\//, '');
  }

  function reactMetadata(el) {
    try {
      var fiber = fiberOf(el);
      var names = [];
      var sourceFile = null;
      var depth = 0;
      while (fiber && depth < 35) {
        var name = componentName(fiber);
        if (name && name.length > 2 && !SKIP_REACT_NAME.test(name) && names.indexOf(name) === -1 && names.length < 6) {
          names.push(name);
        }
        var source = fiber._debugSource || (fiber._debugOwner && fiber._debugOwner._debugSource);
        if (!sourceFile && source && source.fileName && source.lineNumber) {
          var cleaned = cleanSourcePath(source.fileName) + ':' + source.lineNumber +
            (source.columnNumber != null ? ':' + source.columnNumber : '');
          sourceFile = containsSecret(cleaned) ? null : cleaned;
        }
        fiber = fiber.return;
        depth++;
      }
      return {
        reactComponents: names.length
          ? clamp(names.slice().reverse().map(function (n) { return '<' + n + '>'; }).join(' '), BUDGET.reactComponents)
          : null,
        sourceFile: sourceFile ? clamp(sourceFile, BUDGET.sourceFile) : null
      };
    } catch (e) {
      return { reactComponents: null, sourceFile: null };
    }
  }

  function rects(el) {
    var box = el.getBoundingClientRect();
    var viewport = { x: box.x, y: box.y, width: box.width, height: box.height };
    return {
      rectViewport: viewport,
      rectPage: {
        x: box.x + window.scrollX,
        y: box.y + window.scrollY,
        width: box.width,
        height: box.height
      }
    };
  }

  function extract(el) {
    var react = reactMetadata(el);
    var box = rects(el);
    return {
      page: {
        sanitizedUrl: sanitizeUrl(window.location.href),
        title: clamp(document.title || '', 300),
        viewportWidth: window.innerWidth,
        viewportHeight: window.innerHeight,
        scrollX: window.scrollX,
        scrollY: window.scrollY,
        devicePixelRatio: window.devicePixelRatio || 1,
        capturedAt: new Date().toISOString()
      },
      target: {
        tagName: el.tagName.toLowerCase(),
        selector: buildSelector(el),
        textSnippet: textSnippet(el),
        htmlSnippet: htmlSnippet(el),
        attributes: safeAttributes(el),
        accessibility: accessibility(el),
        rectViewport: box.rectViewport,
        rectPage: box.rectPage,
        computedStyles: styleSubset(el),
        reactComponents: react.reactComponents,
        sourceFile: react.sourceFile
      },
      nearbyText: nearbyText(el),
      ancestorPath: ancestorPath(el)
    };
  }

  // --- overlay ------------------------------------------------------------

  var HIGHLIGHT = 'rgba(37, 99, 235, 0.35)';
  var armed = false;
  var box = null;
  var hovered = null;

  function overlay() {
    if (box) return box;
    box = document.createElement('div');
    box.setAttribute('data-multica-grab', '1');
    box.style.cssText = 'position:fixed;z-index:2147483647;pointer-events:none;' +
      'border:2px solid rgb(37,99,235);background:' + HIGHLIGHT + ';border-radius:3px;' +
      'transition:top 40ms linear,left 40ms linear,width 40ms linear,height 40ms linear;';
    (document.documentElement || document.body).appendChild(box);
    return box;
  }

  function moveOverlay(el) {
    var target = overlay();
    var rect = el.getBoundingClientRect();
    target.style.top = Math.max(0, rect.top) + 'px';
    target.style.left = Math.max(0, rect.left) + 'px';
    target.style.width = Math.max(0, rect.width) + 'px';
    target.style.height = Math.max(0, rect.height) + 'px';
    target.style.display = 'block';
  }

  function hideOverlay() {
    if (box) box.style.display = 'none';
  }

  function isOwn(el) {
    return !!(el && el.closest && el.closest('[data-multica-grab]'));
  }

  function onMove(event) {
    if (!armed) return;
    var el = event.target;
    if (!el || el.nodeType !== 1 || isOwn(el)) return;
    if (el === hovered) return;
    hovered = el;
    moveOverlay(el);
  }

  function onClick(event) {
    if (!armed) return;
    var el = event.target;
    if (!el || el.nodeType !== 1 || isOwn(el)) return;
    event.preventDefault();
    event.stopPropagation();
    try {
      report({ type: 'selected', payload: extract(el) });
    } catch (e) {
      report({ type: 'error', reason: 'extract-failed' });
    }
  }

  function onKey(event) {
    if (!armed) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      disarm();
      report({ type: 'exited' });
    }
  }

  function arm() {
    if (armed) return;
    armed = true;
    document.addEventListener('mousemove', onMove, true);
    document.addEventListener('click', onClick, true);
    document.addEventListener('keydown', onKey, true);
    if (document.documentElement) document.documentElement.style.cursor = 'crosshair';
  }

  function disarm() {
    armed = false;
    hovered = null;
    document.removeEventListener('mousemove', onMove, true);
    document.removeEventListener('click', onClick, true);
    document.removeEventListener('keydown', onKey, true);
    if (document.documentElement) document.documentElement.style.cursor = '';
    hideOverlay();
  }

  var badges = [];
  var frame = 0;
  function positionBadges() {
    frame = 0;
    badges.forEach(function(entry) {
      try {
        var element = document.querySelector(entry.selector);
        if (!element) { entry.button.style.display = 'none'; return; }
        var rect = element.getBoundingClientRect();
        entry.button.style.display = rect.width && rect.height && rect.bottom > 0 && rect.top < innerHeight ? 'block' : 'none';
        entry.button.style.left = Math.max(0, Math.min(innerWidth - 24, rect.right - 12)) + 'px';
        entry.button.style.top = Math.max(0, rect.top - 10) + 'px';
      } catch (_) { entry.button.style.display = 'none'; }
    });
  }
  function scheduleBadges() { if (!frame) frame = requestAnimationFrame(positionBadges); }
  function setBadges(notes) {
    badges.forEach(function(entry) { entry.button.remove(); });
    badges = [];
    notes.slice(0, 20).forEach(function(note) {
      var button = document.createElement('button');
      button.setAttribute('data-multica-grab', 'badge');
      button.setAttribute('data-annotation-id', note.id);
      button.type = 'button';
      button.textContent = String(note.number);
      button.title = String(note.note || '').slice(0, 4000);
      button.style.cssText = 'all:initial;position:fixed;z-index:2147483647;width:24px;height:24px;border-radius:6px;background:#e8f0fc;color:#2563eb;font:500 12px/24px sans-serif;font-variant-numeric:tabular-nums;text-align:center;cursor:pointer;box-shadow:0 1px 3px #0002;';
      button.addEventListener('click', function(event) {
        event.preventDefault(); event.stopPropagation();
        var rect = button.getBoundingClientRect();
        report({type:'badge', id:note.id, x:rect.left, y:rect.bottom});
      });
      (document.documentElement || document.body).appendChild(button);
      badges.push({button:button, selector:note.selector});
    });
    scheduleBadges();
  }
  document.addEventListener('scroll', scheduleBadges, true);
  window.addEventListener('resize', scheduleBadges);
  var observer = new MutationObserver(function(records) {
    if (records.some(function(record) { return !isOwn(record.target); })) scheduleBadges();
  });
  observer.observe(document.documentElement, {subtree:true, childList:true, attributes:true, characterData:true});
  // Layout can move without DOM changes (animations, font/image loading).
  setInterval(function() { if (badges.length) scheduleBadges(); }, 250);
  window.__multicaGrab = { arm: arm, disarm: disarm, setBadges: setBadges };
})();
`;
