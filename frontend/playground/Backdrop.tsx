import { useEffect, useState } from 'react'
import { GrainGradient, MeshGradient, StaticMeshGradient } from '@paper-design/shaders-react'

export const backdrops = ['Silk', 'Fold', 'Wave'] as const
export type BackdropName = (typeof backdrops)[number]

/** Lightness, how much of the color's strength to keep, and degrees around the color wheel. */
export type Shade = [light: number, chroma: number, turn: number]
type Shades = Record<BackdropName, Shade[]>

const day: Shades = {
  Silk: [
    [0.965, 0.1, 0],
    [0.62, 0.95, 0],
    [0.985, 0.03, 0],
    [0.86, 0.45, -18],
    [0.9, 0.3, 34],
  ],
  Fold: [
    [0.985, 0.03, 0],
    [0.88, 0.4, -12],
    [0.64, 0.95, 0],
    [0.9, 0.3, 34],
  ],
  Wave: [
    [0.97, 0.06, 0],
    [0.9, 0.35, 24],
    [0.78, 0.65, -10],
    [0.62, 0.95, 0],
  ],
}
const night: Shades = {
  Silk: [
    [0.2, 0.12, 0],
    [0.5, 0.85, 0],
    [0.17, 0.08, 0],
    [0.33, 0.5, -18],
    [0.28, 0.4, 34],
  ],
  Fold: [
    [0.17, 0.08, 0],
    [0.29, 0.45, -12],
    [0.5, 0.85, 0],
    [0.26, 0.4, 34],
  ],
  Wave: [
    [0.19, 0.08, 0],
    [0.27, 0.35, 24],
    [0.37, 0.6, -10],
    [0.5, 0.85, 0],
  ],
}

export function isDark() {
  return document.documentElement.classList.contains('dark')
}

/** Shades of the primary color, as red, green, and blue from 0 to 255. */
export function shadesOf(shades: Shade[]) {
  const pixel = document.createElement('canvas').getContext('2d', { willReadFrequently: true })
  if (!pixel) return null
  const primary = getComputedStyle(document.documentElement).getPropertyValue('--primary')
  return shades.map(([light, chroma, turn]) => {
    pixel.fillStyle = `oklch(from ${primary} ${light} calc(c * ${chroma}) calc(h + ${turn}))`
    pixel.fillRect(0, 0, 1, 1)
    return [...pixel.getImageData(0, 0, 1, 1).data.slice(0, 3)]
  })
}

/** As the hex values that Paper Shaders accepts. */
function readShades(name: BackdropName) {
  return (
    shadesOf((isDark() ? night : day)[name])?.map(
      (color) => '#' + color.map((value) => value.toString(16).padStart(2, '0')).join(''),
    ) ?? null
  )
}

/** Whether shaders work at all, and whether a graphics card runs them. */
export function graphics() {
  const context = document.createElement('canvas').getContext('webgl2')
  if (!context) return 'none'
  const info = context.getExtension('WEBGL_debug_renderer_info')
  const renderer = String(
    context.getParameter(info ? info.UNMASKED_RENDERER_WEBGL : context.RENDERER),
  )
  context.getExtension('WEBGL_lose_context')?.loseContext()
  return /swiftshader|llvmpipe|softpipe|software|basic render/i.test(renderer) ? 'slow' : 'fast'
}

/** Calls back when frames keep coming slower than about 30 a second. */
export function whenSlow(callback: () => void) {
  let last = 0
  let late = 0
  let frame = requestAnimationFrame(function check(now) {
    late = last && now - last > 34 ? late + 1 : Math.max(0, late - 1)
    last = now
    if (late > 12) callback()
    else frame = requestAnimationFrame(check)
  })
  return () => cancelAnimationFrame(frame)
}

export const movesFor = 20_000

/**
 * A soft picture in shades of the primary color, drawn by Paper Shaders. It moves
 * for a while after the page opens, and not at all without a graphics card.
 */
export function Backdrop({ name }: { name: BackdropName }) {
  const [colors, setColors] = useState(() => readShades(name))
  const [power] = useState(graphics)
  const [moving, setMoving] = useState(
    () => power === 'fast' && !window.matchMedia('(prefers-reduced-motion: reduce)').matches,
  )
  useEffect(() => {
    const theme = new MutationObserver(() => setColors(readShades(name)))
    theme.observe(document.documentElement, { attributeFilter: ['class', 'style'] })
    return () => theme.disconnect()
  }, [name])
  useEffect(() => {
    if (!moving) return
    const stop = () => setMoving(false)
    const rest = window.setTimeout(stop, movesFor)
    const watch = whenSlow(stop)
    return () => {
      window.clearTimeout(rest)
      watch()
    }
  }, [moving])
  if (power === 'none' || !colors) return <div className="backdrop-plain absolute inset-0" />
  const canvas = {
    'aria-hidden': true,
    className: 'absolute inset-0 size-full',
    // Soft shapes look the same at a lower resolution, which is far less to draw.
    minPixelRatio: 1,
    maxPixelCount: 900_000,
  }
  if (name === 'Silk')
    return (
      <MeshGradient
        {...canvas}
        colors={colors}
        speed={moving ? 0.22 : 0}
        frame={42_000}
        distortion={0.88}
        swirl={0.38}
      />
    )
  if (name === 'Fold')
    return (
      <StaticMeshGradient
        {...canvas}
        colors={colors}
        positions={42}
        waveX={0.5}
        waveY={0.8}
        mixing={0.6}
      />
    )
  return (
    <GrainGradient
      {...canvas}
      colorBack={colors[0]}
      colors={colors.slice(1)}
      speed={moving ? 0.35 : 0}
      frame={42_000}
      shape="wave"
      softness={1}
      intensity={0}
      noise={0}
    />
  )
}
