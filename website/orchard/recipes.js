// All guides are ordinary links until enhanced. Keep the button focused on change.
export function enhanceRecipes(root) {
  for (const deck of root.querySelectorAll("[data-recipes]")) {
    const next = deck.querySelector("[data-next]");
    if (!next || !next.hidden) continue;
    const cards = deck.querySelectorAll("article");
    let current = Math.floor(Math.random() * cards.length);
    function show() {
      cards.forEach((card, index) => {
        card.hidden = index !== current;
      });
    }
    show();
    next.hidden = false;
    next.onclick = () => {
      current = (current + 1) % cards.length;
      show();
    };
  }
}
