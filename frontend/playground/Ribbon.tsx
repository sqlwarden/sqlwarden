import { useEffect, useRef } from 'react'
import { graphics, isDark, movesFor, shadesOf, whenSlow, type Shade } from './Backdrop'

const along = 160
const across = 48

type Point = [x: number, y: number]
type Curve = [Point, Point, Point, Point]
type Shape = {
  /** The two edges of the strip behind, then of the one in front. */
  strips: [behind: [Curve, Curve], front: [Curve, Curve]]
  /** From the edge that fades out to the crisp one. */
  day: Shade[]
  night: Shade[]
}

const shape: Shape = {
  strips: [
    [
      [
        [0.14, -0.12],
        [0.56, 0.24],
        [0.62, 0.62],
        [0.58, 1.16],
      ],
      [
        [0.44, -0.12],
        [0.8, 0.36],
        [0.72, 0.66],
        [1.16, 1.14],
      ],
    ],
    [
      [
        [-0.62, -0.12],
        [-0.22, 0.42],
        [0.36, 0.66],
        [0.56, 1.16],
      ],
      [
        [0.42, -0.12],
        [0.72, 0.3],
        [0.72, 0.72],
        [0.66, 1.16],
      ],
    ],
  ],
  day: [
    [0.93, 0.35, -25],
    [0.82, 0.7, -22],
    [0.62, 1.05, 0],
    [0.58, 1.05, 28],
    [0.72, 0.95, 62],
    [0.82, 0.7, 95],
  ],
  night: [
    [0.3, 0.5, -6],
    [0.42, 0.85, -4],
    [0.56, 1.1, 0],
    [0.52, 1.15, 22],
    [0.62, 1, 45],
    [0.78, 0.65, 62],
  ],
}

/** Which way the ribbon falls from the top of the page. */
export type RibbonFall = 'right' | 'left'

/**
 * Each strip of the ribbon is stretched between two curves, which nearly meet at the
 * bottom. x is measured from the middle of the page and y from the top, both in page heights.
 */
const vertex = `
attribute vec2 at;
uniform float aspect;
uniform float time;
uniform float shift;
uniform vec2 edges[8];
varying vec2 place;

vec2 curve(vec2 a, vec2 b, vec2 c, vec2 d, float t) {
  float u = 1.0 - t;
  return u * u * u * a + 3.0 * u * u * t * b + 3.0 * u * t * t * c + t * t * t * d;
}

void main() {
  float t = at.x;
  float sway = 0.018 * sin(time * 0.7 + t * 3.0);
  vec2 one = curve(edges[0], edges[1], edges[2], edges[3], t);
  vec2 two = curve(edges[4], edges[5], edges[6], edges[7], t);
  vec2 p = mix(one, two, at.y) + vec2(sway, -sway * 0.5);
  place = at;
  gl_Position = vec4((p.x + shift) * 2.0 / aspect, 1.0 - p.y * 2.0, 0.0, 1.0);
}`

const fragment = `
precision highp float;
uniform vec3 colors[6];
uniform float time;
uniform float strip;
uniform float dark;
uniform float soft;
varying vec2 place;

vec3 ramp(float x) {
  x = clamp(x, 0.0, 1.0) * 5.0;
  vec3 color = colors[0];
  for (int i = 1; i < 6; i++) color = mix(color, colors[i], smoothstep(0.0, 1.0, x - float(i) + 1.0));
  return color;
}

void main() {
  float t = place.x;
  float v = place.y;
  float flow = v + 0.1 * sin(t * 3.4 + strip * 1.7 + time * 0.25) - 0.05;
  vec3 color = ramp(strip < 0.5 ? flow * 0.86 : 0.42 + flow * 0.62);
  // Long soft folds, and threads as fine as silk.
  float fold = sin(v * 9.0 + t * 2.6 + strip * 2.0);
  float threads = sin(v * 210.0 + sin(t * 4.0) * 5.0) * sin(v * 83.0 + t * 3.0);
  color += (0.055 - 0.02 * dark) * fold + 0.004 * threads;
  color += (1.0 - dark * 0.6) * 0.2 * exp(-pow((v - 0.93 - 0.03 * sin(t * 5.0)) / 0.045, 2.0));
  // It darkens toward the turn.
  color *= 1.0 - 0.16 * smoothstep(0.5, 0.85, t) * (1.0 - v);
  float alpha = smoothstep(0.0, strip < 0.5 ? soft + 0.12 * dark : 0.02, v) * smoothstep(1.0, 0.994, v);
  gl_FragColor = vec4(clamp(color, 0.0, 1.0) * alpha, alpha);
}`

/**
 * Falling left, the soft edge still faces the logo, so the strips lie the other way
 * around. The one behind shows past the crisp edge, on the right.
 */
const leftStrips: Shape['strips'] = [
  [
    [
      [0.34, -0.12],
      [0.02, 0.42],
      [-0.46, 0.68],
      [-0.52, 1.16],
    ],
    [
      [0.8, -0.12],
      [0.36, 0.5],
      [-0.2, 0.76],
      [-0.3, 1.16],
    ],
  ],
  [
    [
      [-0.42, -0.12],
      [-0.74, 0.3],
      [-0.76, 0.72],
      [-0.74, 1.16],
    ],
    [
      [0.62, -0.12],
      [0.22, 0.42],
      [-0.36, 0.66],
      [-0.5, 1.16],
    ],
  ],
]

function start(canvas: HTMLCanvasElement, falls: RibbonFall) {
  const { day, night } = shape
  const strips = falls === 'left' ? leftStrips : shape.strips
  const gl = canvas.getContext('webgl', { antialias: true, alpha: true })
  const program = gl?.createProgram()
  if (!gl || !program) return null
  for (const [type, source] of [
    [gl.VERTEX_SHADER, vertex],
    [gl.FRAGMENT_SHADER, fragment],
  ] as const) {
    const shader = gl.createShader(type)
    if (!shader) return null
    gl.shaderSource(shader, source)
    gl.compileShader(shader)
    gl.attachShader(program, shader)
  }
  gl.linkProgram(program)
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) return null
  gl.useProgram(program)

  const points: number[] = []
  for (let i = 0; i < along; i++) {
    for (let j = 0; j < across; j++) {
      const [a, b] = [i / along, (i + 1) / along]
      const [c, d] = [j / across, (j + 1) / across]
      points.push(a, c, b, c, a, d, a, d, b, c, b, d)
    }
  }
  gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer())
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array(points), gl.STATIC_DRAW)
  const at = gl.getAttribLocation(program, 'at')
  gl.enableVertexAttribArray(at)
  gl.vertexAttribPointer(at, 2, gl.FLOAT, false, 0, 0)
  gl.enable(gl.BLEND)
  gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA)
  const uniform = (name: string) => gl.getUniformLocation(program, name)

  let colors: number[] = []
  const recolor = () => {
    colors = (shadesOf(isDark() ? night : day) ?? []).flat().map((value) => value / 255)
  }
  recolor()
  const draw = (time: number) => {
    const scale = Math.min(window.devicePixelRatio || 1, 1.5)
    const width = Math.round(canvas.clientWidth * scale)
    const height = Math.round(canvas.clientHeight * scale)
    if (!width || !height || colors.length === 0) return
    if (canvas.width !== width || canvas.height !== height) {
      canvas.width = width
      canvas.height = height
    }
    gl.viewport(0, 0, width, height)
    gl.clear(gl.COLOR_BUFFER_BIT)
    gl.uniform3fv(uniform('colors'), colors)
    gl.uniform1f(uniform('aspect'), width / height)
    gl.uniform1f(uniform('shift'), falls === 'left' ? -0.1 : 0)
    gl.uniform1f(uniform('soft'), falls === 'left' ? 0.24 : 0.09)
    gl.uniform1f(uniform('time'), time)
    gl.uniform1f(uniform('dark'), isDark() ? 1 : 0)
    strips.forEach((strip, i) => {
      gl.uniform1f(uniform('strip'), 1 - i)
      gl.uniform2fv(uniform('edges'), strip.flat(2))
      gl.drawArrays(gl.TRIANGLES, 0, points.length / 2)
    })
  }
  return { draw, recolor }
}

/** A silky ribbon in the primary color and its neighbors. Moves like the Backdrop does. */
export function Ribbon({ falls, className }: { falls: RibbonFall; className?: string }) {
  const ref = useRef<HTMLCanvasElement>(null)
  useEffect(() => {
    const canvas = ref.current
    const ribbon = canvas && start(canvas, falls)
    if (!ribbon) return
    let time = 0
    const redraw = () => ribbon.draw(time)
    redraw()
    const size = new ResizeObserver(redraw)
    size.observe(canvas)
    const theme = new MutationObserver(() => {
      ribbon.recolor()
      redraw()
    })
    theme.observe(document.documentElement, { attributeFilter: ['class', 'style'] })

    let frame = 0
    let watch = () => {}
    const stop = () => {
      cancelAnimationFrame(frame)
      watch()
    }
    if (graphics() === 'fast' && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      const began = performance.now()
      let last = began
      watch = whenSlow(stop)
      frame = requestAnimationFrame(function move(now) {
        const passed = (now - began) / movesFor
        if (passed >= 1) return stop()
        // Slows down all the way, so nothing stops suddenly.
        time += Math.min((now - last) / 1000, 0.05) * (1 - passed)
        last = now
        redraw()
        frame = requestAnimationFrame(move)
      })
    }
    return () => {
      stop()
      size.disconnect()
      theme.disconnect()
    }
  }, [falls])
  return <canvas ref={ref} aria-hidden="true" className={className} />
}
