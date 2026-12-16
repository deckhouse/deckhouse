$(document).ready(function(){
    const tableContainers = document.querySelectorAll('.table-wrapper > div');

    if (tableContainers.length) {
        tableContainers.forEach(tableContainer => {
            const tableWrapper = tableContainer.parentElement

            new ScrollPosition(tableContainer, tableWrapper);
            new StickyHeaderTable(tableContainer, tableWrapper);
        })
    }

    const versionsTable = document.querySelectorAll('.table-wrapper__versions').length > 0;
    if(versionsTable) {
      const rightSidebar = document.querySelector('.layout-sidebar__sidebar_right');
      rightSidebar.style.minWidth = '0';
    }

    initStabilityTableTooltips();
})

function initStabilityTableTooltips() {
  let lang = document.documentElement.lang;

  if (lang.length === 0) {
    if (window.location.href.includes("deckhouse.ru") || window.location.href.includes("ru.localhost")) {
      lang = "ru";
    } else {
      lang = "en";
    }
  }

  const description = {
    ru: {
      'experiments': {
        title: 'Эксперименты.',
        text: 'Проверка функциональности, эксперименты и тестирование.',
      },
      'pilot-operation': {
        title: 'Опытная эксплуатация.',
        text: 'Проверка функциональности, эксперименты и тестирование. Точечное использование опытными пользователями в окружениях, приравненных к production.',
      },
      'limited-operation': {
        title: 'Ограниченная эксплуатация.',
        text: 'Окружения разработки, пилотные проекты, малозначимые production-окружения.',
      },
      'industrial-operation': {
        title: 'Промышленная эксплуатация.',
        text: 'Production-окружения и приравненные к ним.',
      },
      'critical-systems': {
        title: 'Промышленная эксплуатация в ответственных системах.',
        text: 'Критически важные production-окружения и приравненные к ним.',
      },
      'discontinuation': {
        title: 'Отказ от использования.',
        text: 'Необходимо выводить из использования.',
      },
    },
    en: {
      'experiments': {
        title: 'Experiments.',
        text: 'Functionality checks, experiments, and testing.',
      },
      'pilot-operation': {
        title: 'Beta testing.',
        text: 'Functionality checks, experiments, and testing. Limited use by experienced users in environments equivalent to production.',
      },
      'limited-operation': {
        title: 'Limited use.',
        text: 'Development environments, pilot projects, low-impact production environments.',
      },
      'industrial-operation': {
        title: 'Production use.',
        text: 'Production environments and those equivalent to them.',
      },
      'critical-systems': {
        title: 'Production use in critical systems.',
        text: 'Mission-critical production environments and those equivalent to them.',
      },
      'discontinuation': {
        title: 'Deprecated.',
        text: 'Should be phased out of use.',
      },
    },
  };

  const texts = description[lang] || description.en;

  function createTooltipContent(title, text) {
    const container = document.createElement('div');
    container.innerHTML = `<strong>${title}</strong> ${text}`;

    return container;
  }

  function initTooltip(selector, content) {
    const elements = document.querySelectorAll(selector);
    if (elements.length === 0) return;

    elements.forEach(element => {
      const tooltip = tippy(element, {
        placement: 'top',
        arrow: true,
        theme: 'light-large',
        allowHTML: true,
        content: createTooltipContent(content.title, content.text),
        delay: [300, 0],
        offset: [0, 10],
        duration: [300],
        zIndex: 90,
      });

      element.addEventListener('click', () => {
        setTimeout(() => {
          tooltip.hide();
        }, 2000);
      });
    });
  }

  initTooltip('.stability__table--experiments', texts['experiments']);
  initTooltip('.stability__table--pilot-operation', texts['pilot-operation']);
  initTooltip('.stability__table--limited-operation', texts['limited-operation']);
  initTooltip('.stability__table--industrial-operation', texts['industrial-operation']);
  initTooltip('.stability__table--critical-systems', texts['critical-systems']);
  initTooltip('.stability__table--discontinuation', texts['discontinuation']);
}

class ScrollPosition {
  constructor(tableContainer, tableWrapper) {
    this.tableContainer = tableContainer;
    this.tableWrapper = tableWrapper;
    this.scrollHandler = null;

    this.init();
    this.setupResizeHandler();
  }

  init() {
    this.updateScrollState();
  }

  setupResizeHandler() {
    window.addEventListener('resize', () => {
      this.updateScrollState();
      if (this.tableHead && this.tableBody) {
        this.setShadowsheight();
      }
    });
  }

  updateScrollState() {
    const needsScroll = this.tableContainer.offsetWidth < this.tableContainer.scrollWidth;
    
    if (needsScroll) {
      if (!this.tableWrapper.classList.contains('more')) {
        this.tableWrapper.classList.add('more');
        this.tableWrapper.classList.add('more--on-right');
        
        if (!this.scrollHandler) {
          this.scrollHandler = () => this.handleScroll();
          this.tableContainer.addEventListener('scroll', this.scrollHandler);
        }
        
        this.tableHead = this.tableContainer.querySelector('thead') ?? 0;
        this.tableBody = this.tableContainer.querySelector('tbody') ?? 0;
        if (this.tableHead && this.tableBody) {
          this.setShadowsheight();
        }
        
        this.handleScroll();
      }
    } else {
      this.tableWrapper.classList.remove('more');
      this.tableWrapper.classList.remove('more--on-right');
      this.tableWrapper.classList.remove('more--on-left');
      
      if (this.scrollHandler) {
        this.tableContainer.removeEventListener('scroll', this.scrollHandler);
        this.scrollHandler = null;
      }
    }
  }

  setShadowsheight(){
    if (this.tableHead && this.tableBody) {
      this.tableWrapper.style.setProperty('--table-height', this.tableHead.offsetHeight + this.tableBody.offsetHeight + 'px');
    }
  }

  handleScroll() {
    if (this.tableContainer.scrollLeft + this.tableContainer.offsetWidth === this.tableContainer.scrollWidth) {
      this.tableWrapper.classList.remove('more--on-right');
    } else {
      this.tableWrapper.classList.add('more--on-right');
    }

    if (this.tableContainer.scrollLeft > 0) {
      this.tableWrapper.classList.add('more--on-left');
    } else {
      this.tableWrapper.classList.remove('more--on-left');
    }
  }
}

class StickyHeaderTable {
  constructor(tableContainer,tableWrapper) {
    if (!tableContainer) return;

    this.tableContainer = tableContainer;
    this.tableWrapper = tableWrapper;
    this.wpadminbar = document.querySelector("#wpadminbar");
    this.navBar = document.querySelector(".notification-bar")
    this.tableElement = tableContainer.querySelector('table');
    this.pageHeader = document.querySelector('header');
    this.tableHeader = tableContainer.querySelector('thead');
    this.tableBody = tableContainer.querySelector('tbody');
    this.tableHeaderCopy = null;
    this.isSyncing = false;
    this.isSticky = false;
    this.tableOffset = 0;
    this.navBarHeight = 0;
    this.adminBarHeight = 0;
    this.TopOffset = 0;

    if(!this.tableHeader || !this.tableElement.classList.contains('fixed-header-table')) return;

    this.init();
  }

  init() {
    this.tableHeaderCopy = this.tableElement.querySelector('thead');
    this.initStickyThead();

    window.addEventListener('resize', (evt) => {
      this.initStickyThead(evt.type);
    });

    document.addEventListener('header_change_event', (evt) => this.initStickyThead(evt.type));

    this.tableElement.addEventListener('enabledStickiness.stickyThead', () => this.enableStickiness());
    this.tableElement.addEventListener('disabledStickiness.stickyThead', () => this.disableStickiness());

    this.tableContainer.addEventListener('scroll', () => this.syncScroll(this.tableContainer, this.tableHeaderCopy));

    window.addEventListener('scroll', () => this.updateStickyVisibility());
  }

  updateStickyVisibility() {
    if (!this.isSticky || !this.tableHeaderCopy) return;

    const tableBottom = this.tableElement.getBoundingClientRect().bottom;
    const stickyHeaderBottom = this.TopOffset + this.tableHeaderCopy.offsetHeight;

    this.tableHeaderCopy.style.visibility = tableBottom <= stickyHeaderBottom ? 'hidden' : '';
  }

  initStickyThead(evt = 'default') {
    
    this.calcOffsets(evt);

    stickyThead.apply([this.tableElement], {
      marginTop: this.TopOffset,
      fixedOffset: this.tableOffset,
      cachedHeaderHeight: true,
    });
    this.syncHeadersWidth();
    this.updateStickyVisibility();
  }

  syncHeadersWidth(){
    if (this.tableHeaderCopy) {
      this.tableHeaderCopy.style.width = `${this.tableWrapper.offsetWidth}px`;
    }
  }

  calcOffsets(evtType) {
    this.TopOffset = parseFloat(this.pageHeader.style.getPropertyValue('--sticky-header-height')) || this.pageHeader.clientHeight;

    if (evtType == 'default' || evtType == 'resize') {
      this.updateAdminbarHeight();
      this.updateNavBarHeight();
      this.updateTableOffset();
    }

    if (evtType == 'header_change_event' || evtType == 'resize') {
      this.TopOffset -= this.getNavBarOffset();
    }

    this.TopOffset += this.adminBarHeight;
  }

  getNavBarOffset() {
    if (this.pageHeader.classList.contains('header_small')) {
      return this.navBarHeight;
    }
    else{
      return 0;
    }
  }

  updateTableOffset(){
    this.tableOffset = this.tableHeader.clientHeight + (this.tableWrapper.clientHeight - this.tableBody.clientHeight - this.tableHeader.clientHeight);
  }

  updateAdminbarHeight() {
    if(!this.wpadminbar) return;
    this.adminBarHeight = this.wpadminbar.clientHeight;
  }

  updateNavBarHeight() {
    if(!this.navBar) return;
    const navbarCSSHeight = document.querySelector("html").style.getPropertyValue('--nbar-height');
    this.navBarHeight = Number(navbarCSSHeight.replace(/\D/g, ''));
  }

  syncScroll(source, target) {
    if (!this.isSyncing && this.isSticky) {
      this.isSyncing = true;
      target.scrollLeft = source.scrollLeft;
      this.isSyncing = false;
    }
  }

  isOverflown(element) {
    return element.scrollHeight > element.clientHeight || element.scrollWidth > element.clientWidth;
  }

  waitForHeaderCopyReady(element, callback, interval = 10) {
    const checkOverflow = setInterval(() => {
      if (this.tableContainer.innerWidth === element.innerWidth) {
        clearInterval(checkOverflow);
        callback();
      }
    }, interval);
  }

  enableStickiness() {
    this.isSticky = true;
    if (this.tableHeaderCopy) {
      this.tableHeaderCopy.classList.add('sticky');

      if (this.isOverflown(this.tableContainer)) {
        this.tableHeaderCopy.style.overflow = 'hidden';
        this.tableHeaderCopy.style.visibility = 'hidden';
        this.waitForHeaderCopyReady(this.tableHeaderCopy, () => {
          this.tableHeaderCopy.scrollLeft = this.tableContainer.scrollLeft;
          this.tableHeaderCopy.style.visibility = '';
          this.updateStickyVisibility();
        });
      } else {
        this.updateStickyVisibility();
      }
    }
  }

  disableStickiness() {
    this.isSticky = false;
    if (this.tableHeaderCopy) {
      this.tableHeaderCopy.classList.remove('sticky');
      this.tableHeaderCopy.style.visibility = '';
    }
  }
}
