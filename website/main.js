(function () {
  'use strict';

  var root = document.documentElement;
  var prefersReduced = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  // Theme toggle
  var themeToggle = document.getElementById('themeToggle');
  var iconSun = document.getElementById('themeIconSun');
  var iconMoon = document.getElementById('themeIconMoon');

  function syncThemeIcon() {
    var isDark = root.getAttribute('data-theme') === 'dark';
    if (iconSun && iconMoon) {
      iconSun.hidden = !isDark;
      iconMoon.hidden = isDark;
    }
  }
  syncThemeIcon();

  if (themeToggle) {
    themeToggle.addEventListener('click', function () {
      var next = root.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
      root.setAttribute('data-theme', next);
      try { localStorage.setItem('edo.website.theme', next); } catch (e) {}
      syncThemeIcon();
    });
  }

  // Mobile nav
  var menuToggle = document.getElementById('menuToggle');
  var mobileNav = document.getElementById('mobileNav');
  if (menuToggle && mobileNav) {
    menuToggle.addEventListener('click', function () {
      var open = mobileNav.classList.toggle('open');
      menuToggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    });
    mobileNav.querySelectorAll('a').forEach(function (link) {
      link.addEventListener('click', function () {
        mobileNav.classList.remove('open');
        menuToggle.setAttribute('aria-expanded', 'false');
      });
    });
  }

  // Scroll reveal (Apple smooth stagger)
  var revealEls = document.querySelectorAll('[data-reveal]');
  if ('IntersectionObserver' in window && !prefersReduced) {
    var observer = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (entry.isIntersecting) {
          entry.target.classList.add('is-visible');
          observer.unobserve(entry.target);
        }
      });
    }, { threshold: 0.12, rootMargin: '0px 0px -40px 0px' });

    revealEls.forEach(function (el) { observer.observe(el); });
  } else {
    revealEls.forEach(function (el) { el.classList.add('is-visible'); });
  }

  // Sliding pill helper (used for Workbench + Install tabs)
  function initSlidingTabs(containerId, btnAttr, indicatorSelector, onChange) {
    var container = document.getElementById(containerId);
    if (!container) return;
    var indicator = container.querySelector(indicatorSelector);
    var buttons = Array.prototype.slice.call(container.querySelectorAll('[' + btnAttr + ']'));

    function moveIndicator(activeBtn) {
      if (!indicator || !activeBtn) return;
      indicator.style.width = activeBtn.offsetWidth + 'px';
      indicator.style.transform = 'translateX(' + activeBtn.offsetLeft + 'px)';
    }

    function select(btn) {
      buttons.forEach(function (b) {
        var active = b === btn;
        b.classList.toggle('active', active);
        b.setAttribute('aria-selected', active ? 'true' : 'false');
      });
      moveIndicator(btn);
      if (onChange) onChange(btn.getAttribute(btnAttr));
    }

    buttons.forEach(function (btn) {
      btn.addEventListener('click', function () { select(btn); });
    });

    var initial = container.querySelector('[' + btnAttr + '].active') || buttons[0];
    requestAnimationFrame(function () { moveIndicator(initial); });
    window.addEventListener('resize', function () {
      var cur = container.querySelector('[' + btnAttr + '].active');
      moveIndicator(cur);
    });
  }

  // Workbench tabs
  var panels = document.querySelectorAll('[data-panel]');
  initSlidingTabs('workbenchTabs', 'data-tab', '.segmented-indicator', function (target) {
    panels.forEach(function (panel) {
      panel.classList.toggle('active', panel.getAttribute('data-panel') === target);
    });
  });

  // Install tabs + copy
  var installCommands = {
    standalone: 'git clone --branch main https://github.com/linabellbiu/edo.git\ncd edo\n./edo.sh start',
    control: 'git clone --branch main https://github.com/linabellbiu/edo.git\ncd edo\n./edo.sh control start',
    agent: "sudo chown 10001:10001 edo-agent-token && sudo chmod 400 edo-agent-token\necho 'EDO_AGENT_URL=https://your-control-plane.example' >> .env\n./edo.sh agent start"
  };
  var currentInstall = 'standalone';
  var installPanes = document.querySelectorAll('[data-install-pane]');

  initSlidingTabs('installTabs', 'data-install-tab', '.terminal-indicator', function (target) {
    currentInstall = target;
    installPanes.forEach(function (pane) {
      pane.classList.toggle('active', pane.getAttribute('data-install-pane') === target);
    });
  });

  function copyText(text, btn, idleLabel) {
    function done() {
      btn.classList.add('copied');
      btn.textContent = '已复制';
      setTimeout(function () {
        btn.classList.remove('copied');
        btn.textContent = idleLabel;
      }, 1600);
    }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done).catch(fallback);
    } else {
      fallback();
    }
    function fallback() {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      try { if (document.execCommand('copy')) done(); } catch (e) {}
      document.body.removeChild(ta);
    }
  }

  document.querySelectorAll('[data-copy]').forEach(function (btn) {
    var idle = btn.textContent;
    btn.addEventListener('click', function () {
      copyText(btn.getAttribute('data-copy') || '', btn, idle);
    });
  });

  var copyInstallBtn = document.getElementById('copyInstallBtn');
  if (copyInstallBtn) {
    copyInstallBtn.addEventListener('click', function () {
      copyText(installCommands[currentInstall] || '', copyInstallBtn, '复制命令');
    });
  }

  // Lightbox
  var lightbox = document.getElementById('lightbox');
  var lightboxImg = document.getElementById('lightboxImg');
  var lightboxCaption = document.getElementById('lightboxCaption');
  var lightboxClose = document.getElementById('lightboxClose');

  function closeLightbox() {
    if (!lightbox) return;
    lightbox.classList.remove('open');
    document.body.style.overflow = '';
  }

  document.querySelectorAll('[data-lightbox]').forEach(function (trigger) {
    trigger.addEventListener('click', function () {
      if (!lightbox || !lightboxImg) return;
      var src = trigger.getAttribute('data-lightbox');
      var cap = trigger.getAttribute('data-caption') || '界面预览';
      lightboxImg.src = src;
      lightboxImg.alt = cap;
      if (lightboxCaption) lightboxCaption.textContent = cap;
      lightbox.classList.add('open');
      document.body.style.overflow = 'hidden';
    });
  });

  if (lightboxClose) lightboxClose.addEventListener('click', closeLightbox);
  if (lightbox) {
    lightbox.addEventListener('click', function (e) {
      if (e.target === lightbox) closeLightbox();
    });
  }
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape') closeLightbox();
  });

  // Scroll progress bar, header border, subtle Hero stage scale, nav spy
  var progressBar = document.getElementById('scrollProgress');
  var siteHeader = document.getElementById('siteHeader');
  var heroStage = document.getElementById('heroStage');
  var navLinks = Array.prototype.slice.call(document.querySelectorAll('.nav-links a[href^="#"]'));
  var sections = navLinks.map(function (a) { return document.getElementById(a.getAttribute('href').slice(1)); }).filter(Boolean);

  var ticking = false;
  function onScrollFrame() {
    ticking = false;
    var y = window.scrollY || window.pageYOffset;
    var maxScroll = document.documentElement.scrollHeight - window.innerHeight;

    if (progressBar && maxScroll > 0) {
      progressBar.style.transform = 'scaleX(' + Math.min(1, Math.max(0, y / maxScroll)) + ')';
    }

    if (siteHeader) {
      siteHeader.classList.toggle('scrolled', y > 12);
    }

    if (heroStage && !prefersReduced && y < 700) {
      var ratio = Math.min(1, y / 600);
      var scale = 1 - ratio * 0.025;
      var ty = ratio * -10;
      heroStage.style.transform = 'translate3d(0,' + ty.toFixed(1) + 'px,0) scale(' + scale.toFixed(4) + ')';
    }

    var spyPos = y + 140;
    var activeId = '';
    for (var i = 0; i < sections.length; i++) {
      if (sections[i].offsetTop <= spyPos) activeId = sections[i].id;
    }
    navLinks.forEach(function (link) {
      link.classList.toggle('active', link.getAttribute('href') === '#' + activeId);
    });
  }

  window.addEventListener('scroll', function () {
    if (!ticking) {
      ticking = true;
      requestAnimationFrame(onScrollFrame);
    }
  }, { passive: true });
  onScrollFrame();
})();
