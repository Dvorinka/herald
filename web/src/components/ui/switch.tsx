/** On/off for one row or setting. Stops the click so it can sit in a clickable row. */
export function SwitchButton({ checked, onToggle, label, testId, disabled = false }: { checked: boolean; onToggle: () => void; label: string; testId: string; disabled?: boolean }) {
  return (
    <button type="button" role="switch" aria-checked={checked} aria-label={label} disabled={disabled} className={`switch ${checked ? "on" : ""}`} onClick={(e) => { e.stopPropagation(); onToggle(); }} data-testid={testId} />
  );
}
