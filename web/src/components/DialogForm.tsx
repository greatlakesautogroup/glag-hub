import type { FormEvent, ReactNode } from "react";
import { Button } from "antd";

type Props = {
  pending: boolean;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
  onCancel: () => void;
  submitLabel: string | null;
  disabled?: boolean;
  danger?: boolean;
  children: ReactNode;
};

export function DialogForm({ pending, onSubmit, onCancel, submitLabel, disabled, danger, children }: Props) {
  return (
    <form className="dialog-form" onSubmit={onSubmit} autoComplete="off">
      <fieldset disabled={pending} aria-busy={pending}>
        {children}
        {submitLabel && <div className="form-actions">
          <Button onClick={onCancel} disabled={pending}>Cancel</Button>
          <Button type="primary" htmlType="submit" danger={danger} loading={pending} disabled={disabled}>
            {submitLabel}
          </Button>
        </div>}
      </fieldset>
    </form>
  );
}
