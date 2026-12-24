const dialog = document.querySelector<HTMLDialogElement>('[data-lightbox]')!;

function open(img: HTMLImageElement, button: HTMLButtonElement) {
  const full = img.cloneNode() as HTMLImageElement;
  for (const name of ['srcset', 'sizes', 'class', 'loading']) full.removeAttribute(name);
  full.style.setProperty('--ratio', String(Number(img.getAttribute('width')) / Number(img.getAttribute('height'))));
  dialog.querySelector('img')?.remove();
  dialog.append(full);
  // Safari does not focus a clicked button, and the dialog returns focus to whatever had it.
  button.focus({ preventScroll: true });
  dialog.showModal();
}

for (const img of document.querySelectorAll<HTMLImageElement>(
  '.blog-post :is(.blog-post-cover, .sl-markdown-content) img[width][height]',
)) {
  if (img.closest('a, button')) continue;
  // An image hidden by the current theme has no width of its own.
  const shown = img.clientWidth || dialog.parentElement!.clientWidth;
  if (Number(img.getAttribute('width')) <= shown) continue;
  const button = document.createElement('button');
  button.type = 'button';
  // The light and dark classes hide the button along with its image.
  button.className = `blog-zoom ${img.className}`;
  button.setAttribute('aria-haspopup', 'dialog');
  button.setAttribute('aria-label', `Enlarge image: ${img.alt}`);
  button.addEventListener('click', () => open(img, button));
  img.replaceWith(button);
  button.append(img);
}

dialog.addEventListener('click', (event) => {
  if (!(event.target instanceof HTMLImageElement)) dialog.close();
});
