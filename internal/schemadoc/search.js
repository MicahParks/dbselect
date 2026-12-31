// The list's search, the document's one script. Without it the list is whole and the form stays hidden.
(() => {
  const form = document.querySelector(".find");
  if (!form) return;
  const input = form.querySelector("input");
  const count = form.querySelector(".find-count");
  const items = [...document.querySelectorAll(".toc-list > li")];
  let index;
  const build = () =>
    (index ??= items.map((li) => {
      const section = document.getElementById(decodeURIComponent(li.querySelector("a").hash.slice(1)));
      return { li, name: li.querySelector("a").textContent.toLowerCase(), text: (section?.textContent ?? "").toLowerCase() };
    }));
  const filter = () => {
    const typed = input.value.trim();
    const q = typed.toLowerCase();
    let shown = 0;
    for (const { li, name, text } of build()) {
      const named = name.includes(q);
      const hit = q === "" || named || text.includes(q);
      li.hidden = !hit;
      li.querySelector(".find-why")?.remove();
      if (hit && q !== "" && !named) {
        const why = document.createElement("span");
        why.className = "tag tag-quiet find-why";
        why.textContent = "found inside";
        li.append(" ", why);
      }
      if (hit) shown++;
    }
    for (const group of document.querySelectorAll(".toc-group")) {
      group.hidden = !group.querySelector("li:not([hidden])");
    }
    count.textContent = q === "" ? "" : shown === 0 ? `Nothing matches “${typed}”` : `${shown.toLocaleString("en-US")} of ${items.length.toLocaleString("en-US")} match`;
  };
  form.hidden = false;
  input.addEventListener("input", filter);
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    items.find((li) => !li.hidden)?.querySelector("a").click();
  });
  document.addEventListener("keydown", (event) => {
    const typing = /^(input|textarea|select)$/i.test(document.activeElement?.tagName ?? "");
    if (event.key === "/" && !typing) {
      event.preventDefault();
      input.focus();
    } else if (event.key === "Escape" && document.activeElement === input && input.value !== "") {
      input.value = "";
      filter();
    }
  });
})();
