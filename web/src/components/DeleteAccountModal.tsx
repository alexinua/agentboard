import { useState, type FormEvent } from 'react';
import { api, ApiError } from '../api/client';

interface DeleteAccountModalProps {
  userEmail: string;
  onClose: () => void;
  onDeleted: () => void;
}

export function DeleteAccountModal({ userEmail, onClose, onDeleted }: DeleteAccountModalProps) {
  const [confirmText, setConfirmText] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const canSubmit = confirmText.trim().toUpperCase() === 'DELETE' && !busy;

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    setError('');
    setBusy(true);
    try {
      await api.deleteMyAccount('DELETE');
      onDeleted();
    } catch (err) {
      setError(
        err instanceof ApiError
          ? `${err.code}: ${err.message}`
          : 'Failed to delete your account. Please try again.',
      );
      setBusy(false);
    }
  };

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="delete-account-title">
      <div className="modal-card" style={{ maxWidth: 480 }}>
        <div className="modal-header">
          <h2 id="delete-account-title" style={{ color: 'var(--status-danger, #dc2626)' }}>
            Delete Account &amp; All Data
          </h2>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            disabled={busy}
            onClick={onClose}
          >
            Close
          </button>
        </div>

        <p className="page-desc" style={{ marginBottom: 12 }}>
          You are about to permanently delete <strong>{userEmail}</strong>. This action cannot be
          undone.
        </p>

        <ul
          style={{
            margin: '0 0 14px',
            paddingLeft: 18,
            fontSize: 13.5,
            lineHeight: 1.6,
            color: 'var(--text-secondary)',
          }}
        >
          <li>
            <strong>Permanently deleted:</strong> your account, sessions, OAuth links, solo
            workspaces, projects, tasks, comments, memories, uploaded files, owned AI agents and
            their tokens/vaults, and contact inquiries sent from your email.
          </li>
          <li>
            <strong>Shared team workspaces:</strong> if another human member belongs to a workspace
            you own, ownership will transfer to the next remaining member so your team does not lose
            shared work.
          </li>
        </ul>

        {error && (
          <div className="alert alert-danger" role="alert" style={{ marginBottom: 12 }}>
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit}>
          <div className="field">
            <label htmlFor="delete-account-confirm">
              Type <span className="mono">DELETE</span> to confirm
            </label>
            <input
              id="delete-account-confirm"
              className="input mono"
              autoComplete="off"
              placeholder="DELETE"
              value={confirmText}
              onChange={(e) => setConfirmText(e.target.value)}
              disabled={busy}
            />
          </div>

          <div className="inline-row" style={{ justifyContent: 'flex-end', gap: 10 }}>
            <button
              type="button"
              className="btn btn-secondary"
              disabled={busy}
              onClick={onClose}
            >
              Cancel
            </button>
            <button
              id="btn-confirm-delete-account"
              type="submit"
              className="btn btn-danger"
              disabled={!canSubmit}
            >
              {busy ? 'Deleting…' : 'Permanently Delete Account'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
