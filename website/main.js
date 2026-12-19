(() => {
  'use strict';

  const root = document.documentElement;
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const ease = 'cubic-bezier(.2,.74,.18,1)';
  const header = document.querySelector('header');
  const machine = document.querySelector('.machine');
  const menu = document.querySelector('#menu');
  const nav = document.querySelector('#nav');
  const viewer = document.querySelector('#viewer');
  const viewport = viewer.querySelector('.viewport');
  const zoom = document.querySelector('#zoom');

  document.querySelector('#theme').addEventListener('click', () => {
    const theme = root.dataset.theme === 'dark' ? 'light' : 'dark';
    root.dataset.theme = theme;
    try { localStorage.setItem('edo.website.theme', theme); } catch { /* 隐私模式仅当前页生效 */ }
  });

  function setMenu(open) {
    menu.setAttribute('aria-expanded', String(open));
    nav.classList.toggle('open', open);
  }
  menu.addEventListener('click', event => {
    const open = !nav.classList.contains('open');
    setMenu(open);
    if (open && event.detail === 0) nav.querySelector('a').focus();
  });
  document.addEventListener('click', event => {
    if (!menu.contains(event.target)) setMenu(false);
  });
  header.addEventListener('focusout', event => {
    if (!header.contains(event.relatedTarget)) setMenu(false);
  });
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && nav.classList.contains('open')) {
      setMenu(false);
      menu.focus();
    }
  });
  matchMedia('(max-width: 820px)').addEventListener('change', () => setMenu(false));

  function enter(el, x, y) {
    if (reduced.matches || !el.animate) return;
    el.getAnimations().forEach(animation => animation.cancel());
    el.animate([
      { opacity: .3, transform: 'translate(' + x + 'px, ' + y + 'px)' },
      { opacity: 1, transform: 'none' }
    ], { duration: 450, easing: ease });
  }

  // 将活动标签移入横向视口，不改变页面纵向滚动位置。
  function tabs(list, track) {
    const buttons = [...list.querySelectorAll('[role="tab"]')];
    const panels = buttons.map(button => document.getElementById(button.getAttribute('aria-controls')));
    let index = 0;
    function positionMarker() {
      const active = buttons[index];
      list.style.setProperty('--bar-width', active.offsetWidth + 'px');
      list.style.setProperty('--bar-x', active.offsetLeft + 'px');
      if (active.offsetLeft < list.scrollLeft || active.offsetLeft + active.offsetWidth > list.scrollLeft + list.clientWidth) {
        list.scrollTo({
          left: active.offsetLeft - (list.clientWidth - active.offsetWidth) / 2,
          behavior: reduced.matches ? 'instant' : 'smooth'
        });
      }
    }
    function select(i, fromSwipe = false) {
      const previous = index;
      index = (i + buttons.length) % buttons.length;
      buttons.forEach((button, n) => {
        button.setAttribute('aria-selected', String(index === n));
        button.tabIndex = index === n ? 0 : -1;
        if (track) panels[n].inert = index !== n;
        else panels[n].hidden = index !== n;
      });
      positionMarker();
      if (previous === index || fromSwipe) return;
      if (!track) {
        enter(panels[index], Math.sign(index - previous) * 16, 0);
        return;
      }
      const adjacent = Math.abs(index - previous) === 1;
      track.scrollTo({
        left: panels[index].offsetLeft,
        behavior: adjacent && !reduced.matches && !viewer.open ? 'smooth' : 'instant'
      });
      if (!adjacent && !viewer.open) enter(panels[index], 0, 12);
    }

    // 触屏和触控板保留原生吸附手感，停稳后再同步页签。
    if (track) {
      let timer;
      function settle() {
        const nearest = Math.max(0, Math.min(panels.length - 1, Math.round(track.scrollLeft / panels[1].offsetLeft)));
        if (nearest !== index) select(nearest, true);
      }
      if ('onscrollend' in track) track.addEventListener('scrollend', settle);
      else track.addEventListener('scroll', () => {
        clearTimeout(timer);
        timer = setTimeout(settle, 120);
      });
    }
    if ('ResizeObserver' in window) {
      const resize = new ResizeObserver(positionMarker);
      buttons.forEach(button => resize.observe(button));
      resize.observe(list);
    } else window.addEventListener('resize', positionMarker);

    buttons.forEach((button, i) => {
      button.addEventListener('click', () => select(i));
      button.addEventListener('keydown', event => {
        const destinations = { ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: buttons.length - 1 };
        if (!(event.key in destinations)) return;
        event.preventDefault();
        select(destinations[event.key]);
        buttons[index].focus({ preventScroll: true });
      });
    });
    select(0);
    return {
      step: delta => select(index + delta),
      show(id) {
        const target = panels.findIndex(panel => panel.id === id);
        if (target >= 0) select(target);
      },
      button: () => buttons[index],
      panel: () => panels[index]
    };
  }

  const gallery = tabs(document.querySelector('.gallery .tabs'), document.querySelector('.slides'));
  const install = tabs(document.querySelector('.instructions .tabs'));
  document.querySelectorAll('[data-view]').forEach(link => {
    link.addEventListener('click', () => gallery.show(link.dataset.view));
  });

  function setZoom(expanded, x = .5, y = .5) {
    zoom.setAttribute('aria-pressed', String(expanded));
    viewport.classList.toggle('zoomed', expanded);
    viewport.scrollLeft = expanded ? x * viewport.scrollWidth - viewport.clientWidth / 2 : 0;
    viewport.scrollTop = expanded ? y * viewport.scrollHeight - viewport.clientHeight / 2 : 0;
  }
  function updateViewer() {
    const picture = gallery.panel().querySelector('.console-preview').cloneNode(true);
    const image = picture.querySelector('img');
    image.loading = 'eager';
    picture.style.setProperty('--ratio', image.width / image.height);
    document.querySelector('#viewer-name').textContent = gallery.button().innerText;
    viewport.replaceChildren(picture);
    setZoom(false);
  }
  function step(direction) {
    gallery.step(direction);
    if (viewer.open) updateViewer();
  }
  document.querySelectorAll('[data-step]').forEach(button => {
    button.addEventListener('click', () => step(Number(button.dataset.step)));
  });
  document.querySelectorAll('.screen').forEach(link => {
    link.addEventListener('click', event => {
      if (!viewer.showModal || event.ctrlKey || event.metaKey || event.shiftKey) return;
      event.preventDefault();
      updateViewer();
      viewer.showModal();
    });
  });
  document.querySelector('#close').addEventListener('click', () => viewer.close());
  viewer.addEventListener('click', event => {
    if (event.target === viewer) viewer.close();
  });
  viewer.addEventListener('close', () => {
    viewport.replaceChildren();
    setZoom(false);
    gallery.panel().querySelector('.screen').focus({ preventScroll: true });
  });
  viewer.addEventListener('keydown', event => {
    if (viewport.classList.contains('zoomed')) return;
    if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
      event.preventDefault();
      step(event.key === 'ArrowRight' ? 1 : -1);
    }
  });
  zoom.addEventListener('click', () => setZoom(!viewport.classList.contains('zoomed')));
  viewport.addEventListener('click', event => {
    if (event.target.tagName !== 'IMG') return;
    const bounds = event.target.getBoundingClientRect();
    setZoom(!viewport.classList.contains('zoomed'), (event.clientX - bounds.left) / bounds.width, (event.clientY - bounds.top) / bounds.height);
  });

  // 仅单指横向手势翻页。原图和多指缩放交由浏览器处理。
  function enableViewerSwipe(area) {
    let start;
    area.addEventListener('touchstart', event => {
      start = event.touches.length === 1 && !area.classList.contains('zoomed') ? event.touches[0] : null;
    }, { passive: true });
    area.addEventListener('touchcancel', () => { start = null; });
    area.addEventListener('touchend', event => {
      if (!start) return;
      const dx = event.changedTouches[0].clientX - start.clientX;
      const dy = event.changedTouches[0].clientY - start.clientY;
      start = null;
      if (Math.abs(dx) > 46 && Math.abs(dx) > Math.abs(dy) * 1.5) step(dx < 0 ? 1 : -1);
    }, { passive: true });
  }
  enableViewerSwipe(viewport);

  // 只复制当前可见命令，不把提示符、示例地址或其他模式的命令写进剪贴板。
  document.querySelectorAll('.copy').forEach(button => {
    const label = button.querySelector('span');
    const code = button.nextElementSibling.querySelector('code');
    let reset;
    button.addEventListener('click', async () => {
      clearTimeout(reset);
      try {
        await navigator.clipboard.writeText(code.textContent);
        label.textContent = '已复制';
      } catch {
        const selection = getSelection();
        selection.selectAllChildren(code);
        label.textContent = '请手动复制';
      }
      reset = setTimeout(() => { label.textContent = '复制'; }, 2400);
    });
  });

  function openLinkedDetail() {
    const target = document.getElementById(location.hash.slice(1));
    if (target?.matches('details')) target.open = true;
    if (target?.matches('[role="tabpanel"]')) {
      const preview = target.matches('figure');
      (preview ? gallery : install).show(target.id);
      target.closest('section').scrollIntoView({ block: 'start' });
    }
  }
  window.addEventListener('hashchange', openLinkedDetail);

  const sections = [...nav.querySelectorAll('a')].map(link => [link, document.querySelector(link.hash)]);
  let scheduled = false;
  function onScroll() {
    if (scheduled) return;
    scheduled = true;
    requestAnimationFrame(() => {
      scheduled = false;
      const atEnd = scrollY + innerHeight >= root.scrollHeight - 2;
      // 大屏下相邻锚点可能同时落在页底，优先标记仍在视口中的目标。
      const linked = atEnd && sections.find(([link, section]) =>
        link.hash === location.hash && section.getBoundingClientRect().top >= header.offsetHeight - 1);
      const current = linked || sections.filter(([, section]) => section.getBoundingClientRect().top <= innerHeight * .3 || atEnd).pop();
      sections.forEach(([link]) => {
        if (link === current?.[0]) link.setAttribute('aria-current', 'location');
        else link.removeAttribute('aria-current');
      });
      header.classList.toggle('scrolled', scrollY > 4);
      const offset = reduced.matches ? 0 : Math.min(Math.max(0, scrollY) * .1, 31);
      machine.style.setProperty('--drift', offset + 'px');
    });
  }
  reduced.addEventListener('change', onScroll);
  window.addEventListener('hashchange', onScroll);
  window.addEventListener('scroll', onScroll, { passive: true });
  root.classList.add('ready');
  openLinkedDetail();
  onScroll();

  if ('IntersectionObserver' in window && !reduced.matches) {
    const reveal = new IntersectionObserver(entries => {
      entries.forEach(({ target, isIntersecting }) => {
        if (!isIntersecting) return;
        reveal.unobserve(target);
        if (target.getBoundingClientRect().top < 0) return;
        enter(target, 0, 18);
      });
    });
    document.querySelectorAll('.stage, .features a, .setup-content, .help').forEach(section => reveal.observe(section));
  }
})();
