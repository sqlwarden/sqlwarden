import { useTheme } from '#/components/theme-provider'
import { Button } from '#/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '#/components/ui/select'
import {
  DEFAULT_INTERFACE_FONT,
  INTERFACE_FONTS,
  useInterfaceFont,
} from '#/lib/interface-font/context'
import {
  ACCENT_PRESETS,
  RADIUS_RANGE,
  SURFACE_PRESETS,
  UI_SCALE_RANGE,
  accentSwatchColor,
  useThemeLab,
} from '#/lib/theme-lab/context'

function Picker({
  label,
  value,
  choices,
  onChange,
}: {
  label: string
  value: string
  choices: string[]
  onChange: (value: string) => void
}) {
  return (
    <div className="grid gap-2">
      <span>{label}</span>
      <Select
        items={choices.map((choice) => ({ label: choice, value: choice }))}
        value={value}
        onValueChange={(next) => {
          if (next) onChange(next)
        }}
      >
        <SelectTrigger aria-label={label} className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {choices.map((choice) => (
            <SelectItem key={choice} value={choice}>
              {choice}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  )
}

export function Appearance() {
  const { theme, resolvedTheme, setTheme } = useTheme()
  const { interfaceFont, setInterfaceFont } = useInterfaceFont()
  const lab = useThemeLab()
  const surface = SURFACE_PRESETS.find((p) => p.id === lab.surface) ?? SURFACE_PRESETS[0]
  const accent = lab.accent
  function reset() {
    setTheme('light')
    setInterfaceFont(DEFAULT_INTERFACE_FONT)
    lab.resetThemeLab()
  }
  return (
    <aside
      aria-label="Appearance"
      className="grid gap-5 rounded-xl border bg-sidebar p-4 text-xs md:sticky md:top-4"
    >
      <div className="flex items-center justify-between">
        <h2 className="text-sm font-semibold">Appearance</h2>
        <Button variant="outline" size="sm" onClick={reset}>
          Reset
        </Button>
      </div>
      <div role="group" aria-label="Theme" className="grid grid-cols-3 gap-1">
        {(['light', 'dark', 'system'] as const).map((mode) => (
          <Button
            key={mode}
            className="capitalize"
            variant={theme === mode ? 'secondary' : 'ghost'}
            aria-pressed={theme === mode}
            onClick={() => setTheme(mode)}
          >
            {mode}
          </Button>
        ))}
      </div>
      <Picker
        label="Interface font"
        value={interfaceFont.label}
        choices={INTERFACE_FONTS.map((f) => f.label)}
        onChange={(name) => {
          const font = INTERFACE_FONTS.find((f) => f.label === name)
          if (font) setInterfaceFont(font)
        }}
      />
      <Picker
        label="Surface"
        value={surface.label}
        choices={SURFACE_PRESETS.map((p) => p.label)}
        onChange={(name) => {
          const preset = SURFACE_PRESETS.find((p) => p.label === name)
          if (preset) lab.setSurface(preset.id)
        }}
      />
      <fieldset>
        <legend className="mb-2">Accent</legend>
        <div className="flex flex-wrap gap-1">
          {ACCENT_PRESETS.map((preset) => (
            <Button
              key={preset.id}
              size="icon-sm"
              variant="ghost"
              className="aria-pressed:ring-1 aria-pressed:ring-foreground"
              aria-label={preset.label}
              title={preset.label}
              aria-pressed={accent.kind === 'preset' && accent.id === preset.id}
              onClick={() => lab.setAccent({ kind: 'preset', id: preset.id })}
            >
              <span
                className="size-4 rounded-full"
                style={{ backgroundColor: accentSwatchColor(preset, resolvedTheme === 'dark') }}
              />
            </Button>
          ))}
        </div>
      </fieldset>
      {[
        {
          label: 'Corner radius',
          range: RADIUS_RANGE,
          value: lab.radius,
          unit: 'rem',
          update: lab.setRadius,
        },
        {
          label: 'UI scale',
          range: UI_SCALE_RANGE,
          value: lab.uiScale,
          unit: '%',
          update: lab.setUiScale,
        },
      ].map(({ label, range, value, unit, update }) => (
        <label key={label} className="grid gap-2">
          <span className="flex justify-between">
            {label}
            <span className="font-mono text-muted-foreground">
              {value}
              {unit}
            </span>
          </span>
          <input
            type="range"
            aria-label={label}
            aria-valuetext={value + unit}
            {...range}
            value={value}
            onChange={(e) => update(e.currentTarget.valueAsNumber)}
            className="w-full accent-primary"
          />
        </label>
      ))}
    </aside>
  )
}
