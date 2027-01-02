import {useLayoutEffect, useRef, type ReactNode} from "react";

// The native modal keeps keyboard focus inside and restores it on close.
export function Dialog({onClose, children}: {onClose: () => void; children: ReactNode}) {
    const ref = useRef<HTMLDialogElement>(null);
    useLayoutEffect(() => {
        const dialog = ref.current;
        if (!dialog) return;
        dialog.setAttribute("aria-label", dialog.querySelector("h2")?.textContent?.trim() || "Billing");
        dialog.showModal();
        return () => dialog.close();
    }, []);
    return <dialog ref={ref} className="billing-dialog" onClick={e => {
        if (e.target === e.currentTarget) onClose();
    }} onCancel={e => { e.preventDefault(); onClose(); }}>{children}</dialog>;
}
