// The colours of tempered steel, coolest last. They repeat every six terms, so
// the term number is always printed next to the colour.
const TEMPER = ['#d8b13f', '#a8622f', '#7b4a86', '#43589f', '#2b7da8', '#5b8c82']
const DARK_TEXT = new Set([0])

export const termColor = (t: number) => TEMPER[(((t - 1) % TEMPER.length) + TEMPER.length) % TEMPER.length]
export const termText = (t: number) => (DARK_TEXT.has((((t - 1) % 6) + 6) % 6) ? '#12181b' : '#ffffff')
