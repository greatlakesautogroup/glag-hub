export type GroupedOption = { value: string; label: string; group: string };

export function GroupedOptions({ options }: { options: GroupedOption[] }) {
  return Array.from(new Set(options.map(option => option.group)), group => (
    <optgroup key={group} label={group}>
      {options.filter(option => option.group === group).map(option =>
        <option key={option.value} value={option.value}>{option.label}</option>)}
    </optgroup>
  ));
}
