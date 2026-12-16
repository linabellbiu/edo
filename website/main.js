(function () {
  'use strict';

  var root = document.documentElement;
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
      try {
        localStorage.setItem('edo.website.theme', next);
      } catch (e) {}
      syncThemeIcon();
    });
  }

  // Mobile navigation toggle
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

  // Interactive workbench tabs
  var showcaseTabs = document.querySelectorAll('[data-tab]');
  var showcasePanels = document.querySelectorAll('[data-panel]');
  showcaseTabs.forEach(function (tab) {
    tab.addEventListener('click', function () {
      var target = tab.getAttribute('data-tab');
      showcaseTabs.forEach(function (t) {
        var active = t === tab;
        t.classList.toggle('active', active);
        t.setAttribute('aria-selected', active ? 'true' : 'false');
      });
      showcasePanels.forEach(function (panel) {
        panel.classList.toggle('active', panel.getAttribute('data-panel') === target);
      });
    });
  });

  // Install command tabs & copy
  var installCommands = {
    standalone: [
      'git clone --branch main https://github.com/linabellbiu/edo.git',
      'cd edo',
      './edo.sh start'
    ].join('\n'),
    control: [
      'git clone --branch main https://github.com/linabellbiu/edo.git',
      'cd edo',
      './edo.sh control start'
    ].join('\n'),
    agent: [
      'sudo chown 10001:10001 edo-agent-token',
      'sudo chmod 400 edo-agent-token',
      "echo 'EDO_AGENT_URL=https://your-control-plane.example' >> .env",
      './edo.sh agent start'
    ].join('\n')
  };

  var currentInstallKey = 'standalone';
  var installTabs = document.querySelectorAll('[data-install-tab]');
  var installPanes = document.querySelectorAll('[data-install-pane]');
  var copyInstallBtn = document.getElementById('copyInstallBtn');

  installTabs.forEach(function (tab) {
    tab.addEventListener('click', function () {
      var target = tab.getAttribute('data-install-tab');
      currentInstallKey = target;
      installTabs.forEach(function (t) {
        var active = t === tab;
        t.classList.toggle('active', active);
        t.setAttribute('aria-selected', active ? 'true' : 'false');
      });
      installPanes.forEach(function (pane) {
        pane.classList.toggle('active', pane.getAttribute('data-install-pane') === target);
      });
    });
  });

  function copyText(text, btn, idleLabel) {
    function markCopied() {
      btn.classList.add('copied');
      btn.textContent = '已复制';
      setTimeout(function () {
        btn.classList.remove('copied');
        btn.textContent = idleLabel;
      }, 1800);
    }

    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(markCopied).catch(fallbackCopy);
    } else {
      fallbackCopy();
    }

    function fallbackCopy() {
      var area = document.createElement('textarea');
      area.value = text;
      area.style.position = 'fixed';
      area.style.opacity = '0';
      document.body.appendChild(area);
      area.select();
      try {
        if (document.execCommand('copy')) {
          markCopied();
        }
      } catch (e) {}
      document.body.removeChild(area);
    }
  }

  document.querySelectorAll('[data-copy]').forEach(function (btn) {
    btn.addEventListener('click', function () {
      copyText(btn.getAttribute('data-copy') || '', btn, '复制');
    });
  });

  if (copyInstallBtn) {
    copyInstallBtn.addEventListener('click', function () {
      copyText(installCommands[currentInstallKey] || '', copyInstallBtn, '复制命令');
    });
  }

  // Lightbox image preview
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
    trigger.addEventListener('click', function (e) {
      e.stopPropagation();
      if (!lightbox || !lightboxImg) return;
      var src = trigger.getAttribute('data-lightbox');
      var caption = trigger.getAttribute('data-caption') || '界面预览';
      lightboxImg.src = src;
      lightboxImg.alt = caption;
      if (lightboxCaption) lightboxCaption.textContent = caption;
      lightbox.classList.add('open');
      document.body.style.overflow = 'hidden';
    });
  });

  if (lightboxClose) {
    lightboxClose.addEventListener('click', closeLightbox);
  }
  if (lightbox) {
    lightbox.addEventListener('click', function (e) {
      if (e.target === lightbox) closeLightbox();
    });
  }
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape') closeLightbox();
  });

  // Scroll spy for header nav links
  var navLinks = Array.prototype.slice.call(document.querySelectorAll('.nav-links a[href^="#"]'));
  var sectionIds = navLinks.map(function (a) { return a.getAttribute('href').slice(1); });
  var sections = sectionIds.map(function (id) { return document.getElementById(id); }).filter(Boolean);

  function updateActiveNav() {
    var scrollPos = window.scrollY + 120;
    var activeId = '';
    for (var i = 0; i < sections.length; i++) {
      if (sections[i].offsetTop <= scrollPos) {
        activeId = sections[i].id;
      }
    }
    navLinks.forEach(function (link) {
      link.classList.toggle('active', link.getAttribute('href') === '#' + activeId);
    });
  }

  window.addEventListener('scroll', updateActiveNav, { passive: true });
  updateActiveNav();
})();
