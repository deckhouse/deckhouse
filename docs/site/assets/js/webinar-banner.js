(() => {
  const banner = document.querySelector('.webinar-banner');
  const header = banner?.closest('.header--ik-ru');
  if (!banner || !header) return;
  const anchor = banner.querySelector('a');
  const defaultTitle = anchor.textContent;

  // WordPress returns local date/time strings without its UTC+3 offset.
  function parseTime(value) {
    if (!value) return null;
    if (!/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(value)) return NaN;
    return Date.parse(value.replace(' ', 'T') + '+03:00');
  }

  function show(notification) {
    if (notification?.activation !== true || notification.type !== 'webinar' || !notification.timer) return;

    const start = parseTime(notification.timer.start);
    const end = parseTime(notification.timer.end);
    const now = Date.now();
    if (Number.isNaN(start) || Number.isNaN(end) || (start && now <= start) || (end && now > end)) return;

    // Decode the WP editor's HTML without inserting its markup into the page.
    const template = document.createElement('template');
    template.innerHTML = notification.content || '';
    const text = template.content.textContent.trim();
    const link = notification.link;
    const url = link?.url ? new URL(link.url, 'https://deckhouse.ru/') : null;
    const hasLink = url && ['https:', 'http:'].includes(url.protocol);
    if (!text && !hasLink) return;

    const time = banner.querySelector('time');
    time.hidden = !end;
    if (end) {
      time.dateTime = notification.timer.end.slice(0, 10);
      time.textContent = new Intl.DateTimeFormat('ru-RU', {
        timeZone: 'Europe/Moscow', day: 'numeric', month: 'long',
      }).format(end);
    }

    const title = banner.querySelector('.webinar-banner__text');
    title.textContent = text;
    title.hidden = !text;

    anchor.hidden = !hasLink;
    if (hasLink) {
      anchor.href = url.href;
      anchor.textContent = link.title || defaultTitle;
      anchor.target = link.target === '_blank' ? '_blank' : '_self';
      anchor.rel = 'noopener';
    }

    banner.hidden = false;
    return true;
  }

  // Restore the last active announcement synchronously on full-page navigation.
  // Recheck its schedule locally and revalidate against WP on every page.
  const cacheKey = 'docs.webinar.ru';
  try {
    show(JSON.parse(sessionStorage.getItem(cacheKey)));
  } catch {
    // Storage can be disabled or contain an outdated response.
  }

  async function refresh() {
    let active = null;
    try {
      const response = await fetch('https://deckhouse.ru/wp-json/components/v1/notification-bar', {
        credentials: 'omit',
        signal: AbortSignal.timeout(5000),
      });
      if (response.ok) {
        const notification = (await response.json()).ru?.notification;
        if (banner.hidden) banner.classList.add('webinar-banner--enter');
        if (show(notification)) active = notification;
      }
    } catch {
      // The documentation remains usable when WordPress is unavailable.
    }

    if (!active) banner.hidden = true;
    try {
      if (active) sessionStorage.setItem(cacheKey, JSON.stringify(active));
      else sessionStorage.removeItem(cacheKey);
    } catch {
      // Rendering does not depend on storage being available.
    }
  }

  refresh();
})();
