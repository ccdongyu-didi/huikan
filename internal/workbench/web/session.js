(() => {
  const request = window.fetch.bind(window);
  const publicPage = ['/login','/register'].includes(location.pathname);
  const channel = 'BroadcastChannel' in window ? new BroadcastChannel('huikan-auth') : null;
  const clear = () => { document.documentElement.style.visibility = 'hidden'; };
  let leaving = false;
  const leave = () => {
    if (leaving) return;
    leaving = true;
    clear();
    window.dispatchEvent(new Event("huikan-session-ended"));
    location.replace('/login');
  };
  channel?.addEventListener('message', leave);
  window.authChanged = () => { channel?.postMessage('changed'); leave(); };
  window.fetch = async (...args) => {
    if (leaving) throw Error("会话已结束");
    const scope = document.documentElement.dataset.workspace;
    if (scope && typeof args[0] === 'string' && args[0].startsWith('/api/')) {
      const headers = new Headers(args[1]?.headers);
      headers.set('X-Workspace',scope);
      args[1] = {...args[1],headers};
    }
    const response = await request(...args);
    if (response.headers.get('X-Workspace-Changed')) {
      leave();
      throw Error('工作台已切换，请刷新');
    }
    if (!publicPage && response.status === 401) leave();
    return response;
  };
  window.authAPI = async (url, body) => {
    const response = await fetch(url, body === undefined ? {} : {
      method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)
    });
    if (response.status === 204) return;
    const result = await response.json();
    if (!response.ok) throw Error(result.error || '请求失败');
    return result;
  };
  if (publicPage) return;
  let current;
  const verify = async () => {
    try {
      const me = await authAPI('/api/me');
      const state = JSON.stringify(me);
      if ((current && state !== current) || (document.querySelector('.app-shell') && !me.workspaceAvailable)) return leave();
      current = state;
      const name = document.querySelector('.member-name');
      if (name) name.textContent = me.username;
      document.documentElement.style.visibility = '';
    } catch { leave(); }
  };
  addEventListener('pagehide', clear);
  addEventListener('pageshow', e => e.persisted ? location.reload() : verify());
  document.addEventListener('visibilitychange', () => document.hidden ? clear() : verify());
  setInterval(() => { if (!document.hidden) verify(); }, 60000);
  document.addEventListener('click', async e => {
    if (!e.target.closest('[data-logout]')) return;
    try { await authAPI('/api/auth/logout',{}); authChanged(); }
    catch { alert('退出失败，请检查网络后重试'); }
  });
})();
