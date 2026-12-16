document.addEventListener('DOMContentLoaded', () => {
    const header = document.querySelector('header');
    const banner = header?.querySelector('.webinar-banner');
    const hasProductMenu = !!header?.querySelector('.ik-header__row2');
    const directionThreshold = 8;
    const bannerFadeDistance = 24;
    let bannerHeight = 0;
    let mainRowHeight = 0;
    let menuHeight = 0;
    let directionStart = Math.max(0, window.scrollY);
    let anchorScroll = false;
    let anchorTimer;

    function stickyHeight() {
        return menuHeight - (header?.classList.contains('header_product-only') ? mainRowHeight : 0);
    }

    function publishHeight() {
        const height = stickyHeight() + 'px';
        if (header.style.getPropertyValue('--sticky-header-height') === height) return;
        header.style.setProperty('--sticky-header-height', height);
        document.dispatchEvent(new Event('header_change_event'));
    }

    function setProductOnly(collapsed) {
        if (header.classList.contains('header_product-only') === collapsed) return;
        header.classList.toggle('header_product-only', collapsed);
        publishHeight();
    }

    function updateBanner(top) {
        const visible = Math.max(0, bannerHeight - top);
        header.style.setProperty('--ik-sheet-offset', visible + 'px');
        banner.style.setProperty('--webinar-opacity', Math.min(1, visible / bannerFadeDistance));
        header.classList.toggle('header_at-top', top <= bannerHeight);
    }

    function scrollHeader() {
        const top = Math.max(0, window.scrollY);
        updateBanner(top);
        if (!hasProductMenu) return;
        if (anchorScroll) {
            keepMenuForAnchor();
            return;
        }
        if (top < bannerHeight + mainRowHeight) {
            setProductOnly(false);
            directionStart = top;
            return;
        }
        if (header.querySelector('.ik-header-sheet--open, .ik-header__row2--open')) {
            directionStart = top;
            return;
        }

        // Measure the direction change from the last turning point, not the last event.
        const collapsed = header.classList.contains('header_product-only');
        directionStart = collapsed ? Math.max(directionStart, top) : Math.min(directionStart, top);
        if (Math.abs(top - directionStart) < directionThreshold) return;
        if (!collapsed && header.querySelector('.ik-header__row1 :focus-visible')) return;
        setProductOnly(!collapsed);
        directionStart = top;
    }

    function keepMenuForAnchor() {
        anchorScroll = true;
        setProductOnly(false);
        directionStart = Math.max(0, window.scrollY);
        clearTimeout(anchorTimer);
        anchorTimer = setTimeout(() => { anchorScroll = false; }, 150);
    }

    function updateHeaderOffset() {
        bannerHeight = banner?.offsetHeight || 0;
        menuHeight = (header?.offsetHeight || 0) - bannerHeight;
        document.documentElement.style.setProperty('--header-offset', menuHeight + 'px');
        if (!banner) return;

        mainRowHeight = header.querySelector('.ik-header__row1')?.offsetHeight || 0;
        header.parentElement.style.setProperty('--webinar-height', bannerHeight + 'px');
        header.style.setProperty('--header-main-row-height', mainRowHeight + 'px');
        updateBanner(Math.max(0, window.scrollY));
        if (window.scrollY < bannerHeight + mainRowHeight) header.classList.remove('header_product-only');
        publishHeight();
    }

    updateHeaderOffset();

    if (header) {
        const observer = new ResizeObserver(updateHeaderOffset);
        observer.observe(header);
        if (banner) observer.observe(banner);
    }

    if (banner) {
        window.addEventListener('scroll', scrollHeader, { passive: true });
        window.addEventListener('hashchange', keepMenuForAnchor);
        if (location.hash) keepMenuForAnchor();
        document.addEventListener('click', event => {
            const link = event.target.closest('a[href]');
            if (link?.hash && link.origin === location.origin && link.pathname === location.pathname) {
                keepMenuForAnchor();
            }
        });
    }

    const navigationContainer = document.querySelector('.navigation__container');

    if (!navigationContainer) {
        return;
    }

    const sidebarAndToc = document.querySelectorAll('.layout-sidebar .sidebar__wrapper-inner');
    let lastScroll = window.scrollY;
    let rafPending = false;

    // navigationContainer.offsetHeight is stable (doesn't depend on page content),
    // but reading it forces a full reflow on large DOMs. We prime the cache on the
    // 'load' event (after first paint) and use 0 as a safe fallback until then.
    let cachedNavigationHeight = 0;
    window.addEventListener('load', () => {
        cachedNavigationHeight = navigationContainer.offsetHeight;
        const newTop = updateTop();
        scrollHandler(newTop);
    }, { once: true });

    function applyHeaderOffsets() {
        const visibleBanner = Math.max(0, bannerHeight - Math.max(0, window.scrollY));
        const headerHeight = stickyHeight() + visibleBanner;
        navigationContainer.style.top = `${headerHeight}px`;
        sidebarAndToc.forEach(e => {
            e.style.top = `${headerHeight}px`;
        });
        return { headerHeight, navigationHeight: cachedNavigationHeight };
    }

    function updateTop() {
        const { headerHeight, navigationHeight } = applyHeaderOffsets();
        return headerHeight + navigationHeight;
    }

    let isScroll = true;

    function hideNavigation() {
        navigationContainer.classList.add('hidden');
        lastScroll = window.scrollY;
        sidebarAndToc.forEach(e => {
            e.classList.remove('top');
            e.style.removeProperty('--scroll-top');
        });
    }

    function hideNavigationOnAnchor() {
        const hash = decodeURIComponent(window.location.hash.replace('#', ''));
        if (!hash) {
            return;
        }

        if (!document.getElementById(hash)) {
            return;
        }

        isScroll = false;
        hideNavigation();
        setTimeout(() => {
            isScroll = true;
        }, 500);
    }

    function scrollHandler(newTopValue) {
        if (!isScroll) return;

        const scrollWindowTop = window.scrollY;
        if (scrollWindowTop > lastScroll) {
            navigationContainer.classList.add('hidden');
            lastScroll = scrollWindowTop;
            sidebarAndToc.forEach(e => {
                e.classList.remove('top');
                e.style.removeProperty('--scroll-top');
            });
        } else {
            navigationContainer.classList.remove('hidden');
            lastScroll = scrollWindowTop;
            sidebarAndToc.forEach(e => {
                e.style.setProperty('--scroll-top', `${newTopValue}px`);
                e.classList.add('top');
            });
        }
    }

    document.addEventListener('click', (event) => {
        const target = event.target;
        if (!(target instanceof Element)) {
            return;
        }

        const tocLink = target.closest('.toc-sidebar__item-link');
        const anchorLink = target.closest('.anchorjs-link');
        const faqHeading = target.closest('.docs.faq__container h3');

        if (tocLink || anchorLink || faqHeading) {
            isScroll = false;
            hideNavigation();
            setTimeout(() => {
                isScroll = true;
            }, 500);
        }
    });

    const initTop = updateTop();
    scrollHandler(initTop);

    if (banner) {
        document.addEventListener('header_change_event', () => {
            const top = updateTop();
            sidebarAndToc.forEach(sidebar => {
                if (sidebar.classList.contains('top')) sidebar.style.setProperty('--scroll-top', top + 'px');
            });
        });
    }

    window.addEventListener('scroll', () => {
        if (rafPending) return;
        rafPending = true;
        requestAnimationFrame(() => {
            rafPending = false;
            const newTop = updateTop();
            scrollHandler(newTop);
        });
    });

    window.addEventListener('resize', () => {
        cachedNavigationHeight = navigationContainer.offsetHeight;
        const newTop = updateTop();
        scrollHandler(newTop)
    });

    window.addEventListener('hashchange', hideNavigationOnAnchor);
    window.addEventListener('load', hideNavigationOnAnchor);

    if (window.scrollY > 0) {
        hideNavigation();
    }

    hideNavigationOnAnchor();
});
