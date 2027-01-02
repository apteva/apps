import { useState, useRef } from "react";
// ─── In-panel dialog system ────────────────────────────────────────
//
// Replaces window.alert / confirm / prompt — those break our themed
// design (native chrome, no Apteva styling) and block the JS thread.
// Each helper returns a Promise; render the returned `dialogs` element
// once near the top of the component so dialogs/toasts can mount.
//
// API:
//   const d = useDialogs();
//   const ok = await d.confirm({ title, body, confirmLabel, danger });
//   const txt = await d.text({ title, label, initialValue });
//   const result = await d.form({ title, fields, submitLabel });
//   d.toast({ message, level });   // non-blocking; auto-dismiss
//   {d.element}                    // mount once
//
// Each blocking call returns null on cancel.

interface FieldSpec {
  name: string;
  label: string;
  type?: "text" | "number" | "date" | "select" | "textarea";
  initialValue?: string;
  options?: { value: string; label: string }[];
  placeholder?: string;
  required?: boolean;
}

type DialogState =
  | {
      kind: "confirm";
      title: string;
      body?: string;
      confirmLabel: string;
      cancelLabel: string;
      danger: boolean;
      resolve: (ok: boolean) => void;
    }
  | {
      kind: "form";
      title: string;
      body?: string;
      fields: FieldSpec[];
      submitLabel: string;
      resolve: (values: Record<string, string> | null) => void;
    };

interface ToastState {
  id: number;
  message: string;
  level: "info" | "error";
}

export function useDialogs() {
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const [toasts, setToasts] = useState<ToastState[]>([]);
  const toastIdRef = useRef(0);

  const close = (resolveValue: unknown) => {
    if (dialog) {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      (dialog.resolve as any)(resolveValue);
    }
    setDialog(null);
  };

  const confirm = (opts: {
    title: string;
    body?: string;
    confirmLabel?: string;
    cancelLabel?: string;
    danger?: boolean;
  }) =>
    new Promise<boolean>((resolve) => {
      setDialog({
        kind: "confirm",
        title: opts.title,
        body: opts.body,
        confirmLabel: opts.confirmLabel ?? "Confirm",
        cancelLabel: opts.cancelLabel ?? "Cancel",
        danger: !!opts.danger,
        resolve,
      });
    });

  const text = (opts: {
    body?: string;
    title: string;
    label?: string;
    initialValue?: string;
    placeholder?: string;
    submitLabel?: string;
    multiline?: boolean;
    required?: boolean;
  }) =>
    new Promise<string | null>((resolve) => {
      const f: FieldSpec = {
        name: "value",
        label: opts.label ?? "",
        type: opts.multiline ? "textarea" : "text",
        initialValue: opts.initialValue ?? "",
        placeholder: opts.placeholder,
        required: opts.required,
      };
      setDialog({
        kind: "form",
        title: opts.title,
        body: opts.body,
        fields: [f],
        submitLabel: opts.submitLabel ?? "Save",
        resolve: (v) => resolve(v ? v.value : null),
      });
    });

  const form = (opts: {
    title: string;
    body?: string;
    fields: FieldSpec[];
    submitLabel?: string;
  }) =>
    new Promise<Record<string, string> | null>((resolve) => {
      setDialog({
        kind: "form",
        title: opts.title,
        body: opts.body,
        fields: opts.fields,
        submitLabel: opts.submitLabel ?? "Save",
        resolve,
      });
    });

  const toast = (opts: { message: string; level?: "info" | "error" }) => {
    const id = ++toastIdRef.current;
    setToasts((cur) => [
      ...cur,
      { id, message: opts.message, level: opts.level ?? "info" },
    ]);
    window.setTimeout(() => {
      setToasts((cur) => cur.filter((t) => t.id !== id));
    }, 5000);
  };

  const element = (
    <>
      {dialog && (
        <DialogShell
          dialog={dialog}
          onConfirm={() => close(true)}
          onCancel={() => close(dialog.kind === "form" ? null : false)}
          onSubmit={(values) => close(values)}
        />
      )}
      {toasts.length > 0 && (
        <div className="fixed bottom-4 right-4 z-50 flex flex-col gap-2 pointer-events-none">
          {toasts.map((t) => (
            <div
              key={t.id}
              className={`pointer-events-auto px-4 py-2 rounded shadow-lg border text-sm max-w-md ${
                t.level === "error"
                  ? "bg-bg border-red text-red"
                  : "bg-bg border-border text-text"
              }`}
            >
              {t.message}
            </div>
          ))}
        </div>
      )}
    </>
  );

  return { confirm, text, form, toast, element };
}

function DialogShell({
  dialog,
  onConfirm,
  onCancel,
  onSubmit,
}: {
  dialog: DialogState;
  onConfirm: () => void;
  onCancel: () => void;
  onSubmit: (values: Record<string, string>) => void;
}) {
  const [values, setValues] = useState<Record<string, string>>(() => {
    if (dialog.kind === "form") {
      const init: Record<string, string> = {};
      for (const f of dialog.fields) init[f.name] = f.initialValue ?? "";
      return init;
    }
    return {};
  });

  const [problem, setProblem] = useState("");
  const submit = () => {
    if (dialog.kind === "form") {
      // Required-field validation before submit.
      for (const f of dialog.fields) {
        if (f.required && !(values[f.name] ?? "").trim()) {
          setProblem(f.label + " is required");
          return;
        }
      }
      onSubmit(values);
    } else {
      onConfirm();
    }
  };

  return (
    <div
      className="fixed inset-0 z-40 bg-bg/70 flex items-start justify-center pt-24"
      onClick={(e) => {
        // Click-outside cancels.
        if (e.target === e.currentTarget) onCancel();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={dialog.title}
        className="bg-bg border border-border rounded shadow-xl w-[28rem] max-w-full overflow-auto max-h-[80vh] flex flex-col"
      >
        <div className="px-4 py-3 border-b border-border">
          <h2 className="text-sm font-medium text-text">{dialog.title}</h2>
          {dialog.body && (
            <p className="text-xs text-text-muted mt-1 whitespace-pre-line">
              {dialog.body}
            </p>
          )}
        </div>
        {dialog.kind === "form" && (
          <div className="px-4 py-3 flex-1 overflow-auto space-y-3">
            {problem && (
              <p role="alert" className="text-red">
                {problem}
              </p>
            )}
            {dialog.fields.map((f) => (
              <div key={f.name}>
                {f.label && (
                  <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                    {f.label}
                    {f.required && <span className="text-red ml-1">*</span>}
                  </label>
                )}
                {f.type === "textarea" ? (
                  <textarea
                    autoFocus={dialog.fields.indexOf(f) === 0}
                    aria-label={f.label}
                    value={values[f.name] ?? ""}
                    onChange={(e) =>
                      setValues((v) => ({ ...v, [f.name]: e.target.value }))
                    }
                    placeholder={f.placeholder}
                    className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm min-h-[80px]"
                  />
                ) : f.type === "select" ? (
                  <select
                    aria-label={f.label}
                    value={values[f.name] ?? ""}
                    onChange={(e) =>
                      setValues((v) => ({ ...v, [f.name]: e.target.value }))
                    }
                    className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm"
                  >
                    {(f.options ?? []).map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </select>
                ) : (
                  <input
                    autoFocus={dialog.fields.indexOf(f) === 0}
                    type={f.type ?? "text"}
                    aria-label={f.label}
                    value={values[f.name] ?? ""}
                    onChange={(e) =>
                      setValues((v) => ({ ...v, [f.name]: e.target.value }))
                    }
                    placeholder={f.placeholder}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" && f.type !== "textarea") submit();
                    }}
                    className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm"
                  />
                )}
              </div>
            ))}
          </div>
        )}
        <div className="px-4 py-3 border-t border-border flex items-center gap-2 justify-end">
          <button
            type="button"
            onClick={onCancel}
            className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input"
          >
            {dialog.kind === "confirm" ? dialog.cancelLabel : "Cancel"}
          </button>
          <button
            type="button"
            onClick={submit}
            className={
              dialog.kind === "confirm" && dialog.danger
                ? "px-3 py-1 text-sm bg-red text-bg rounded hover:bg-red/90"
                : "px-3 py-1 text-sm bg-accent text-bg rounded hover:bg-accent/90"
            }
          >
            {dialog.kind === "confirm"
              ? dialog.confirmLabel
              : dialog.submitLabel}
          </button>
        </div>
      </div>
    </div>
  );
}
