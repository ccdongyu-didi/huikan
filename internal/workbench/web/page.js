// One visit owns its DOM, listeners, observers and cancellable requests.
function createPage(template, mount) {
  let visit;
  return {
    open() {
      if (visit) return;
      const controller = new AbortController();
      const {signal} = controller;
      const fragment = template.content.cloneNode(true);
      const nodes = [...fragment.children];
      template.after(fragment);
      const on = (target, event, handler) => target.addEventListener(event, handler, {signal});
      const observe = (target, handler) => {
        if (typeof ResizeObserver !== "function") return;
        const observer = new ResizeObserver(entries => {
          if (!signal.aborted) handler(entries);
        });
        observer.observe(target);
        signal.addEventListener("abort", () => observer.disconnect(), {once:true});
      };
      const close = () => {
        controller.abort();
        for (const node of nodes) node.remove();
      };
      try {
        visit = {close, refresh: mount({signal, on, observe})};
      } catch (error) {
        close();
        throw error;
      }
    },
    load() { return visit?.refresh?.(); },
    close() {
      visit?.close();
      visit = undefined;
    }
  };
}
