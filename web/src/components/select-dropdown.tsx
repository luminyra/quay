import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "cn";

export interface Option {
  value: string;
  label: string;
}

// SelectDropdown picks one of a few options with shadcn's Select.
export function SelectDropdown({
  id,
  items,
  value,
  onChange,
  placeholder,
  disabled,
  size,
  className,
  "aria-label": label,
  "aria-invalid": invalid,
}: {
  id?: string;
  items: Option[];
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  size?: "sm" | "default";
  className?: string;
  "aria-label"?: string;
  "aria-invalid"?: boolean;
}) {
  return (
    <Select items={items} value={value} onValueChange={(v) => onChange(String(v ?? ""))} disabled={disabled}>
      <SelectTrigger id={id} size={size} aria-label={label} aria-invalid={invalid} className={cn("w-full", className)}>
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent alignItemWithTrigger={false}>
        {items.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
