// Points the footer's language link at the same page in the other language.
//
// The footer is also served over SSI on pages it knows nothing about, so the
// link carries a fallback address, and the page it is on is only known here.
// Paths with a language prefix (the in-cluster build) swap the prefix; the
// public site swaps the host.
//
// The footer is the site-footer island. Its link is printed from the data block
// next to the mount point, and the island prints it again from that data when it
// mounts (on scroll), so a change to the link alone would be undone. Both are
// changed: the link a reader may click before the island mounts, and the data it
// mounts from.
document.addEventListener('DOMContentLoaded', function () {
  const data = document.getElementById('ik-footer-data');
  const links = document.querySelectorAll('[data-ik-island="site-footer"] a[hreflang]');

  function editData(change) {
    if (!data) return;
    try {
      const payload = JSON.parse(data.textContent);
      change(payload);
      data.textContent = JSON.stringify(payload);
    } catch (error) {
      // A data block that does not parse is the island's to report; the link
      // keeps its fallback address.
    }
  }

  // Pages without a twin in the other language (CSE documentation, see
  // docs/documentation/_layouts/default.html) get the footer through SSI
  // anyway; drop its language link instead of pointing it at a 404.
  if (document.querySelector('meta[name="page:lang-switch"][content="disabled"]')) {
    links.forEach(function (link) {
      link.remove();
    });
    editData(function (payload) {
      delete payload.language;
    });
    return;
  }

  const isRuPath = (pathname) => /^\/ru(\/|$)/.test(pathname);
  const isEnPath = (pathname) => /^\/en(\/|$)/.test(pathname);

  function swapHostname(hostname) {
    const staticMap = {
      'deckhouse.io': 'deckhouse.ru',
      'deckhouse.ru': 'deckhouse.io',
      'localhost': 'ru.localhost',
      'ru.localhost': 'localhost'
    };

    if (staticMap[hostname]) return staticMap[hostname];
    if (hostname.includes('deckhouse.ru.')) return hostname.replace('deckhouse.ru.', 'deckhouse.');
    if (hostname.includes('deckhouse-ru')) return hostname.replace('deckhouse-ru', 'deckhouse');
    if (hostname.includes('deckhouse')) return hostname.replace('deckhouse', 'deckhouse-ru');

    return null;
  }

  function buildTargetUrl() {
    const url = new URL(window.location.href);

    if (isRuPath(url.pathname)) {
      url.pathname = url.pathname.replace(/^\/ru(?=\/|$)/, '/en');
      return url.toString();
    }

    if (isEnPath(url.pathname)) {
      url.pathname = url.pathname.replace(/^\/en(?=\/|$)/, '/ru');
      return url.toString();
    }

    const newHostname = swapHostname(url.hostname);
    if (!newHostname) return null;

    url.hostname = newHostname;
    return url.toString();
  }

  const targetUrl = buildTargetUrl();
  if (!targetUrl || targetUrl === window.location.href) return;

  links.forEach(function (link) {
    link.setAttribute('href', targetUrl);
  });
  editData(function (payload) {
    if (payload.language) payload.language.url = targetUrl;
  });
});
