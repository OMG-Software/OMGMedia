# OMGMedia's look

OMGMedia uses OMG Software's brand: switch orange (`#FF761F`), charcoal (`#151515`) and the outlined toggle.

## Icon

Like the other projects' icons, it's the toggle with the project's symbol cut out of the knob. OMGMedia's is a television with a play button.

- [icon.svg](icon.svg) is the full toggle, for 48 px and larger. The icons that TVs show, in `internal/mediaserver/icons`, are made from it. The JPEGs fill the corners with charcoal.
- [favicon.svg](../../web/public/favicon.svg) is the knob alone, for smaller sizes. The web interface and the browser's tab use it.

## Colours

They're at the top of [styles.css](../../web/src/styles.css), for the light and the dark theme. The neutral colours are those of Persephone's "Knob" themes.

- `--brand` is for filling things: the main button, or how much of a film has been watched. Text on it is `--on-brand`.
- `--accent` is for text, icons and outlines. In the light theme it's a darker orange, as switch orange can't be read on a light page.
- `--problem` is for errors. In the dark theme it's a pale red, to keep it apart from the orange.

The browser tests check the contrast in both themes.
