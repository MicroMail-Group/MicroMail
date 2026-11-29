import {
  Forward,
  Globe,
  HardDrive,
  KeyRound,
  LogIn,
  Mail,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  UserPlus,
  Users,
  X,
} from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useAppDispatch } from '../store/hooks';
import { showToast } from '../store/slices/uiSlice';

interface UserAccount {
  id: string;
  email: string;
  display_name: string;
  created_at: number;
}

interface DomainItem {
  id: string;
  domain: string;
  dkim_selector: string;
  is_primary: boolean;
  enabled: boolean;
  created_at: number;
  user_count: number;
  forwarder_count: number;
  message_count: number;
}

interface ForwarderItem {
  id: string;
  source_email: string;
  domain: string;
  destinations: string[];
  keep_copy: boolean;
  enabled: boolean;
  created_at: number;
  updated_at: number;
}

interface StorageStats {
  db_size_bytes: number;
  blobs_size_bytes: number;
  blobs_file_count: number;
  orphaned_file_count: number;
  orphaned_bytes: number;
  message_count: number;
  trash_spam_count: number;
}

const formatBytes = (bytes: number) => {
  if (!bytes || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val < 10 && idx > 0 ? val.toFixed(1) : Math.round(val)} ${units[idx]}`;
};

export const AdminAccountsView: React.FC = () => {
  const dispatch = useAppDispatch();
  const [domains, setDomains] = useState<DomainItem[]>([]);
  const [selectedDomain, setSelectedDomain] = useState<string>('ALL');
  const [activeTab, setActiveTab] = useState<'mailboxes' | 'forwarders'>('mailboxes');

  const [users, setUsers] = useState<UserAccount[]>([]);
  const [forwarders, setForwarders] = useState<ForwarderItem[]>([]);
  const [storageStats, setStorageStats] = useState<StorageStats | null>(null);
  const [isCleaningStorage, setIsCleaningStorage] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [isSpinning, setIsSpinning] = useState(false);
  const [search, setSearch] = useState('');
  const [isSearchOpen, setIsSearchOpen] = useState(false);
  const searchInputRef = useRef<HTMLInputElement>(null);

  // Add Domain Modal
  const [isAddDomainOpen, setIsAddDomainOpen] = useState(false);
  const [newDomainName, setNewDomainName] = useState('');
  const [newDomainSelector, setNewDomainSelector] = useState('default');
  const [domainError, setDomainError] = useState<string | null>(null);

  // Create User Modal
  const [isCreateOpen, setIsCreateOpen] = useState(false);
  const [newLocalPart, setNewLocalPart] = useState('');
  const [newUserDomain, setNewUserDomain] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [newDisplayName, setNewDisplayName] = useState('');
  const [createError, setCreateError] = useState<string | null>(null);

  // Edit User Modal (Display Name + Optional Password)
  const [editUserModal, setEditUserModal] = useState<UserAccount | null>(null);
  const [editDisplayName, setEditDisplayName] = useState('');
  const [editPassword, setEditPassword] = useState('');
  const [editUserError, setEditUserError] = useState<string | null>(null);

  // Create / Edit Forwarder Modal
  const [isForwarderModalOpen, setIsForwarderModalOpen] = useState(false);
  const [editingForwarder, setEditingForwarder] = useState<ForwarderItem | null>(null);
  const [fwdLocalPart, setFwdLocalPart] = useState('');
  const [fwdDomain, setFwdDomain] = useState('');
  const [fwdDestinations, setFwdDestinations] = useState('');
  const [fwdKeepCopy, setFwdKeepCopy] = useState(false);
  const [fwdEnabled, setFwdEnabled] = useState(true);
  const [fwdError, setFwdError] = useState<string | null>(null);

  const fetchAll = useCallback(async () => {
    setIsLoading(true);
    try {
      const [domRes, usrRes, fwdRes, stoRes] = await Promise.all([
        fetch('/api/admin/domains'),
        fetch('/api/admin/users'),
        fetch('/api/admin/forwarders'),
        fetch('/api/admin/storage/stats'),
      ]);
      if (domRes.ok) {
        const domData: DomainItem[] = (await domRes.json()) || [];
        setDomains(domData);
        if (domData.length > 0) {
          setNewUserDomain((prev) => prev || domData[0].domain);
          setFwdDomain((prev) => prev || domData[0].domain);
        }
      }
      if (usrRes.ok) {
        setUsers((await usrRes.json()) || []);
      }
      if (fwdRes.ok) {
        setForwarders((await fwdRes.json()) || []);
      }
      if (stoRes.ok) {
        setStorageStats(await stoRes.json());
      }
    } catch (err) {
      console.error('Failed to fetch accounts/domains:', err);
    } finally {
      setIsLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchAll();
  }, [fetchAll]);

  const handleRefresh = async () => {
    if (isSpinning || isLoading) return;
    setIsSpinning(true);
    const minTimer = new Promise((resolve) => setTimeout(resolve, 650));
    try {
      await fetchAll();
      await minTimer;
      dispatch(showToast({ message: 'Domains, accounts & forwarders refreshed', type: 'success' }));
    } catch (err) {
      console.error(err);
      dispatch(showToast({ message: 'Failed to refresh list', type: 'error' }));
    } finally {
      setIsSpinning(false);
    }
  };

  // Domain Actions
  const handleAddDomain = async (e: React.FormEvent) => {
    e.preventDefault();
    setDomainError(null);
    try {
      const res = await fetch('/api/admin/domains', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          domain: newDomainName.trim().toLowerCase(),
          dkim_selector: newDomainSelector.trim() || 'default',
        }),
      });
      if (!res.ok) {
        throw new Error((await res.text()) || 'Failed to add domain');
      }
      const created: DomainItem = await res.json();
      setIsAddDomainOpen(false);
      setNewDomainName('');
      setNewDomainSelector('default');
      setSelectedDomain(created.domain);
      await fetchAll();
      dispatch(
        showToast({
          message: `Domain ${created.domain} added with DKIM key generated`,
          type: 'success',
        })
      );
    } catch (err: any) {
      setDomainError(err.message);
    }
  };

  const handleDeleteDomain = async (dom: DomainItem) => {
    if (dom.is_primary) return;
    if (
      !confirm(
        `Remove domain "${dom.domain}"?\n\nThis will permanently delete ALL ${dom.user_count} mailbox(es), ${dom.message_count} email(s), ${dom.forwarder_count} forwarder(s), and the DKIM key tied to ${dom.domain}.`
      )
    ) {
      return;
    }

    try {
      const res = await fetch(`/api/admin/domains/${dom.id}`, { method: 'DELETE' });
      if (!res.ok) {
        throw new Error((await res.text()) || 'Failed to delete domain');
      }
      if (selectedDomain === dom.domain) {
        setSelectedDomain('ALL');
      }
      await fetchAll();
      dispatch(showToast({ message: `Domain ${dom.domain} and tied data removed`, type: 'info' }));
    } catch (err: any) {
      dispatch(showToast({ message: err.message, type: 'error' }));
    }
  };

  // User Actions
  const openCreateUserModal = () => {
    const defaultDom =
      selectedDomain !== 'ALL' ? selectedDomain : domains[0]?.domain || '';
    setNewUserDomain(defaultDom);
    setNewLocalPart('');
    setNewDisplayName('');
    setNewPassword('');
    setCreateError(null);
    setIsCreateOpen(true);
  };

  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    setCreateError(null);

    const local = newLocalPart.trim().toLowerCase();
    const fullEmail = local.includes('@') ? local : `${local}@${newUserDomain}`;

    try {
      const res = await fetch('/api/admin/users', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          email: fullEmail,
          password: newPassword,
          display_name: newDisplayName || fullEmail.split('@')[0],
        }),
      });

      if (!res.ok) {
        const txt = await res.text();
        throw new Error(txt || 'Failed to create user');
      }

      setIsCreateOpen(false);
      await fetchAll();
      dispatch(showToast({ message: `Mailbox ${fullEmail} created`, type: 'success' }));
    } catch (err: any) {
      setCreateError(err.message);
    }
  };

  const openEditUserModal = (u: UserAccount) => {
    setEditUserModal(u);
    setEditDisplayName(u.display_name || '');
    setEditPassword('');
    setEditUserError(null);
  };

  const handleUpdateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editUserModal) return;
    setEditUserError(null);

    try {
      const res = await fetch(`/api/admin/users/${editUserModal.id}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          display_name: editDisplayName,
          password: editPassword || undefined,
        }),
      });

      if (!res.ok) {
        throw new Error((await res.text()) || 'Failed to update account');
      }

      setEditUserModal(null);
      await fetchAll();
      dispatch(showToast({ message: `Updated ${editUserModal.email}`, type: 'success' }));
    } catch (err: any) {
      setEditUserError(err.message);
    }
  };

  const handleDeleteUser = async (user: UserAccount) => {
    if (
      !confirm(
        `Are you sure you want to delete mailbox "${user.email}"? All emails and blobs will be removed.`
      )
    ) {
      return;
    }

    try {
      const res = await fetch(`/api/admin/users/${user.id}`, { method: 'DELETE' });
      if (!res.ok) {
        const txt = await res.text();
        alert(`Error: ${txt}`);
        return;
      }
      await fetchAll();
      dispatch(showToast({ message: `Deleted ${user.email}`, type: 'info' }));
    } catch (err) {
      console.error(err);
    }
  };

  const handleSwitchUser = async (user: UserAccount) => {
    try {
      const res = await fetch(`/api/admin/users/${user.id}/switch`, { method: 'POST' });
      if (!res.ok) {
        const txt = await res.text();
        alert(`Error: ${txt}`);
        return;
      }
      window.location.reload();
    } catch (err) {
      console.error('Failed to switch user:', err);
    }
  };

  // Forwarder Actions
  const openCreateForwarderModal = () => {
    const defaultDom =
      selectedDomain !== 'ALL' ? selectedDomain : domains[0]?.domain || '';
    setEditingForwarder(null);
    setFwdLocalPart('');
    setFwdDomain(defaultDom);
    setFwdDestinations('');
    setFwdKeepCopy(false);
    setFwdEnabled(true);
    setFwdError(null);
    setIsForwarderModalOpen(true);
  };

  const openEditForwarderModal = (f: ForwarderItem) => {
    const [local, dom] = f.source_email.split('@');
    setEditingForwarder(f);
    setFwdLocalPart(local || '');
    setFwdDomain(dom || f.domain);
    setFwdDestinations(f.destinations.join(', '));
    setFwdKeepCopy(f.keep_copy);
    setFwdEnabled(f.enabled);
    setFwdError(null);
    setIsForwarderModalOpen(true);
  };

  const handleSaveForwarder = async (e: React.FormEvent) => {
    e.preventDefault();
    setFwdError(null);

    const local = fwdLocalPart.trim().toLowerCase();
    const sourceEmail = local.includes('@') ? local : `${local}@${fwdDomain}`;
    const destList = fwdDestinations
      .split(/[\n,;]+/)
      .map((s) => s.trim().toLowerCase())
      .filter(Boolean);

    if (destList.length === 0) {
      setFwdError('Enter at least one destination email address.');
      return;
    }

    try {
      const url = editingForwarder
        ? `/api/admin/forwarders/${editingForwarder.id}`
        : '/api/admin/forwarders';
      const method = editingForwarder ? 'PUT' : 'POST';

      const res = await fetch(url, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          source_email: sourceEmail,
          destinations: destList,
          keep_copy: fwdKeepCopy,
          enabled: fwdEnabled,
        }),
      });

      if (!res.ok) {
        throw new Error((await res.text()) || 'Failed to save forwarder');
      }

      setIsForwarderModalOpen(false);
      await fetchAll();
      dispatch(
        showToast({
          message: editingForwarder
            ? `Updated forwarder ${sourceEmail}`
            : `Created forwarder ${sourceEmail}`,
          type: 'success',
        })
      );
    } catch (err: any) {
      setFwdError(err.message);
    }
  };

  const handleToggleForwarder = async (f: ForwarderItem) => {
    try {
      const res = await fetch(`/api/admin/forwarders/${f.id}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          source_email: f.source_email,
          destinations: f.destinations,
          keep_copy: f.keep_copy,
          enabled: !f.enabled,
        }),
      });
      if (res.ok) {
        await fetchAll();
      }
    } catch (err) {
      console.error(err);
    }
  };

  const handleDeleteForwarder = async (f: ForwarderItem) => {
    if (!confirm(`Delete forwarder "${f.source_email}" -> ${f.destinations.join(', ')}?`)) {
      return;
    }
    try {
      const res = await fetch(`/api/admin/forwarders/${f.id}`, { method: 'DELETE' });
      if (!res.ok) {
        throw new Error((await res.text()) || 'Failed to delete forwarder');
      }
      await fetchAll();
      dispatch(showToast({ message: `Deleted forwarder ${f.source_email}`, type: 'info' }));
    } catch (err: any) {
      dispatch(showToast({ message: err.message, type: 'error' }));
    }
  };

  const handleCleanupStorage = async (purgeDays: number) => {
    if (
      purgeDays > 0 &&
      !confirm(
        `Purge Trash & Spam messages older than ${purgeDays} days, remove orphaned blobs, and compact the database?`
      )
    ) {
      return;
    }

    setIsCleaningStorage(true);
    try {
      const res = await fetch('/api/admin/storage/cleanup', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ purge_older_than_days: purgeDays }),
      });
      if (!res.ok) {
        throw new Error((await res.text()) || 'Storage cleanup failed');
      }
      const data = await res.json();
      await fetchAll();
      dispatch(
        showToast({
          message: `Cleaned ${data.removed_orphans} orphaned file(s)${
            data.purged_messages > 0 ? ` & purged ${data.purged_messages} old message(s)` : ''
          } (${formatBytes(data.reclaimed_bytes)} reclaimed)`,
          type: 'success',
        })
      );
    } catch (err: any) {
      dispatch(showToast({ message: err.message, type: 'error' }));
    } finally {
      setIsCleaningStorage(false);
    }
  };

  const filteredUsers = users.filter((u) => {
    const dom = u.email.split('@')[1]?.toLowerCase() || '';
    const matchesDomain = selectedDomain === 'ALL' || dom === selectedDomain.toLowerCase();
    const matchesSearch =
      u.email.toLowerCase().includes(search.toLowerCase()) ||
      u.display_name?.toLowerCase().includes(search.toLowerCase());
    return matchesDomain && matchesSearch;
  });

  const filteredForwarders = forwarders.filter((f) => {
    const matchesDomain =
      selectedDomain === 'ALL' || f.domain.toLowerCase() === selectedDomain.toLowerCase();
    const matchesSearch =
      f.source_email.toLowerCase().includes(search.toLowerCase()) ||
      f.destinations.some((d) => d.toLowerCase().includes(search.toLowerCase()));
    return matchesDomain && matchesSearch;
  });

  const activeDomainObj = domains.find((d) => d.domain === selectedDomain);

  return (
    <div className="flex-1 flex flex-col h-full bg-slate-50 dark:bg-slate-950 overflow-y-auto p-6 md:p-8">
      <div className="max-w-5xl mx-auto w-full space-y-6 pb-12">
        {/* Top Header */}
        <div className="flex flex-col md:flex-row md:items-center justify-between gap-4 pb-6 border-b border-slate-200 dark:border-slate-800">
          <div className="flex items-center gap-3">
            <div className="w-10 h-10 rounded-xl bg-gradient-to-tr from-blue-600 to-indigo-600 text-white flex items-center justify-center shadow-md shadow-blue-500/20 flex-shrink-0">
              <Users className="w-6 h-6 flex-shrink-0" />
            </div>
            <div>
              <h1 className="text-xl font-bold text-slate-900 dark:text-slate-100">
                Domains, Mailboxes & Forwarders
              </h1>
              <p className="text-xs text-slate-400">
                Manage hosted domains, login mailboxes per domain, and admin-only forwarder addresses
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            {/* Refresh */}
            <button
              type="button"
              onClick={handleRefresh}
              disabled={isSpinning || isLoading}
              className="w-8 h-8 rounded-full flex items-center justify-center text-slate-400 hover:text-slate-600 dark:hover:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-all active:scale-95 disabled:opacity-50"
              title="Refresh"
              aria-label="Refresh"
            >
              <RefreshCw
                className={`w-4 h-4 transition-transform duration-300 ${
                  isSpinning || isLoading ? 'animate-spin text-indigo-500' : ''
                }`}
              />
            </button>

            <button
              type="button"
              onClick={() => {
                setDomainError(null);
                setIsAddDomainOpen(true);
              }}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full text-xs font-medium bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-700 text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-slate-800 shadow-xs transition-all"
            >
              <Globe className="w-3.5 h-3.5 text-indigo-500" />
              <span>Add Domain</span>
            </button>

            {activeTab === 'mailboxes' ? (
              <button
                type="button"
                onClick={openCreateUserModal}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full text-xs font-medium btn-primary shadow-sm transition-all active:scale-95"
              >
                <UserPlus className="w-3.5 h-3.5" />
                <span>New Mailbox</span>
              </button>
            ) : (
              <button
                type="button"
                onClick={openCreateForwarderModal}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full text-xs font-medium btn-primary shadow-sm transition-all active:scale-95"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>New Forwarder</span>
              </button>
            )}
          </div>
        </div>

        {/* Domain Switcher & Per-Domain Stats */}
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => setSelectedDomain('ALL')}
              className={`px-3.5 py-2 rounded-xl text-xs font-semibold border transition-all flex items-center gap-2 ${
                selectedDomain === 'ALL'
                  ? 'bg-slate-900 text-white dark:bg-white dark:text-slate-900 border-slate-900 dark:border-white shadow-sm'
                  : 'bg-white dark:bg-slate-900 text-slate-600 dark:text-slate-300 border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700'
              }`}
            >
              <Globe className="w-3.5 h-3.5" />
              <span>All Domains ({domains.length})</span>
            </button>

            {domains.map((dom) => {
              const active = selectedDomain === dom.domain;
              return (
                <div
                  key={dom.id}
                  className={`group rounded-xl text-xs border transition-all flex items-center overflow-hidden ${
                    active
                      ? 'bg-slate-900 text-white dark:bg-white dark:text-slate-900 border-slate-900 dark:border-white shadow-sm'
                      : 'bg-white dark:bg-slate-900 text-slate-700 dark:text-slate-200 border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700'
                  }`}
                >
                  <button
                    type="button"
                    onClick={() => setSelectedDomain(dom.domain)}
                    className="px-3.5 py-2 flex items-center gap-2 text-left"
                  >
                    <span className="font-semibold font-mono">{dom.domain}</span>
                    {dom.is_primary && (
                      <span
                        className={`px-1.5 py-0.5 text-[10px] rounded font-semibold ${
                          active
                            ? 'bg-white/20 text-white dark:bg-slate-900/15 dark:text-slate-900'
                            : 'bg-indigo-50 text-indigo-700 dark:bg-indigo-950/60 dark:text-indigo-300'
                        }`}
                      >
                        Primary
                      </span>
                    )}
                    <span
                      className={`text-[11px] ${
                        active ? 'text-white/75 dark:text-slate-600' : 'text-slate-400'
                      }`}
                    >
                      {dom.user_count}m · {dom.forwarder_count}f
                    </span>
                  </button>
                  {!dom.is_primary && (
                    <button
                      type="button"
                      onClick={() => handleDeleteDomain(dom)}
                      title={`Remove domain ${dom.domain} and all tied accounts`}
                      className={`pr-2.5 pl-1 py-2 transition-colors ${
                        active
                          ? 'text-white/70 hover:text-rose-300 dark:text-slate-500 dark:hover:text-rose-600'
                          : 'text-slate-400 hover:text-rose-600'
                      }`}
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              );
            })}
          </div>

          {activeDomainObj && (
            <div className="grid grid-cols-3 gap-3">
              <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-xl p-3 flex items-center justify-between">
                <span className="text-xs text-slate-400">Mailboxes on {activeDomainObj.domain}</span>
                <strong className="text-sm font-bold text-slate-900 dark:text-slate-100">
                  {activeDomainObj.user_count}
                </strong>
              </div>
              <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-xl p-3 flex items-center justify-between">
                <span className="text-xs text-slate-400">Forwarders</span>
                <strong className="text-sm font-bold text-slate-900 dark:text-slate-100">
                  {activeDomainObj.forwarder_count}
                </strong>
              </div>
              <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-xl p-3 flex items-center justify-between">
                <span className="text-xs text-slate-400">Stored Messages</span>
                <strong className="text-sm font-bold text-slate-900 dark:text-slate-100">
                  {activeDomainObj.message_count}
                </strong>
              </div>
            </div>
          )}
        </div>

        {/* Sub-Tabs + Search Bar Row */}
        <div className="flex flex-wrap items-center justify-between gap-4 min-h-[36px]">
          <div className="flex items-center gap-2">
            <div className="inline-flex p-1 bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xs">
              <button
                type="button"
                onClick={() => setActiveTab('mailboxes')}
                className={`px-3 py-1.5 rounded-lg text-xs font-semibold flex items-center gap-1.5 transition-all ${
                  activeTab === 'mailboxes'
                    ? 'bg-slate-900 text-white dark:bg-white dark:text-slate-900 shadow-xs'
                    : 'text-slate-500 hover:text-slate-800 dark:hover:text-slate-200'
                }`}
              >
                <Mail className="w-3.5 h-3.5" />
                <span>Mailboxes ({filteredUsers.length})</span>
              </button>
              <button
                type="button"
                onClick={() => setActiveTab('forwarders')}
                className={`px-3 py-1.5 rounded-lg text-xs font-semibold flex items-center gap-1.5 transition-all ${
                  activeTab === 'forwarders'
                    ? 'bg-slate-900 text-white dark:bg-white dark:text-slate-900 shadow-xs'
                    : 'text-slate-500 hover:text-slate-800 dark:hover:text-slate-200'
                }`}
              >
                <Forward className="w-3.5 h-3.5" />
                <span>Forwarders ({filteredForwarders.length})</span>
              </button>
            </div>

            {!isSearchOpen ? (
              <button
                type="button"
                onClick={() => {
                  setIsSearchOpen(true);
                  setTimeout(() => searchInputRef.current?.focus(), 50);
                }}
                aria-label="Filter list"
                className="w-8 h-8 rounded-full flex items-center justify-center bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 text-slate-500 hover:text-slate-700 dark:hover:text-slate-200 shadow-2xs transition-all"
              >
                <Search className="w-4 h-4" />
              </button>
            ) : (
              <div className="relative flex items-center bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-full px-3 py-1.5 shadow-sm w-64 sm:w-72">
                <Search className="w-3.5 h-3.5 text-slate-400 flex-shrink-0" />
                <input
                  ref={searchInputRef}
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Escape') {
                      if (search) setSearch('');
                      else setIsSearchOpen(false);
                    }
                  }}
                  placeholder="Filter by email or name..."
                  className="w-full bg-transparent text-xs text-slate-900 dark:text-slate-100 placeholder-slate-400 px-2 focus:outline-none"
                />
                <button
                  type="button"
                  onClick={() => {
                    setSearch('');
                    setIsSearchOpen(false);
                  }}
                  className="text-slate-400 hover:text-slate-600"
                >
                  <X className="w-3.5 h-3.5" />
                </button>
              </div>
            )}
          </div>
        </div>

        {/* Mailboxes Table */}
        {activeTab === 'mailboxes' ? (
          <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-2xl shadow-sm overflow-hidden">
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 dark:bg-slate-800/60 text-slate-400 uppercase tracking-wider font-semibold border-b border-slate-100 dark:border-slate-800">
                  <tr>
                    <th className="p-3.5">Mailbox Email</th>
                    <th className="p-3.5">Display Name</th>
                    <th className="p-3.5">Created Date</th>
                    <th className="p-3.5 text-right">Actions</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                  {filteredUsers.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="p-8 text-center text-slate-400">
                        No mailboxes match your filter.
                      </td>
                    </tr>
                  ) : (
                    filteredUsers.map((u) => (
                      <tr
                        key={u.id}
                        className="hover:bg-slate-50/60 dark:hover:bg-slate-800/40 transition-colors"
                      >
                        <td className="p-3.5 font-medium font-mono text-slate-900 dark:text-slate-100">
                          <div className="flex items-center gap-2">
                            <Mail className="w-3.5 h-3.5 text-indigo-500 flex-shrink-0" />
                            <span>{u.email}</span>
                            {u.email.toLowerCase().startsWith('postmaster@') && (
                              <span className="px-1.5 py-0.5 text-[10px] font-semibold bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300 border border-slate-200 dark:border-slate-700 rounded-md">
                                System
                              </span>
                            )}
                          </div>
                        </td>
                        <td className="p-3.5 text-slate-700 dark:text-slate-300">
                          {u.display_name || '—'}
                        </td>
                        <td className="p-3.5 text-slate-400">
                          {new Date(u.created_at * 1000).toLocaleDateString([], {
                            year: 'numeric',
                            month: 'short',
                            day: 'numeric',
                          })}
                        </td>
                        <td className="p-3.5 text-right space-x-1">
                          <button
                            type="button"
                            onClick={() => handleSwitchUser(u)}
                            className="w-8 h-8 inline-flex items-center justify-center text-slate-400 hover:text-emerald-600 dark:hover:text-emerald-400 hover:bg-emerald-50 dark:hover:bg-emerald-950/40 rounded-full transition-all active:scale-95"
                            title={`Switch session to ${u.email}`}
                          >
                            <LogIn className="w-4 h-4" />
                          </button>
                          <button
                            type="button"
                            onClick={() => openEditUserModal(u)}
                            className="w-8 h-8 inline-flex items-center justify-center text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-full transition-all active:scale-95"
                            title="Edit Account / Password"
                          >
                            <Pencil className="w-4 h-4" />
                          </button>
                          <button
                            type="button"
                            onClick={() => handleDeleteUser(u)}
                            className="w-8 h-8 inline-flex items-center justify-center text-slate-400 hover:text-rose-600 hover:bg-rose-50 dark:hover:bg-rose-950/40 rounded-full transition-all active:scale-95"
                            title="Delete Account"
                          >
                            <Trash2 className="w-4 h-4" />
                          </button>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        ) : (
          /* Forwarders Table */
          <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-2xl shadow-sm overflow-hidden">
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-50 dark:bg-slate-800/60 text-slate-400 uppercase tracking-wider font-semibold border-b border-slate-100 dark:border-slate-800">
                  <tr>
                    <th className="p-3.5">Forwarder Address</th>
                    <th className="p-3.5">Forwards To</th>
                    <th className="p-3.5">Options</th>
                    <th className="p-3.5">Status</th>
                    <th className="p-3.5 text-right">Actions</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                  {filteredForwarders.length === 0 ? (
                    <tr>
                      <td colSpan={5} className="p-8 text-center text-slate-400">
                        No forwarders configured{selectedDomain !== 'ALL' ? ` for ${selectedDomain}` : ''}.
                        Forwarder addresses route incoming mail without creating a login account.
                      </td>
                    </tr>
                  ) : (
                    filteredForwarders.map((f) => (
                      <tr
                        key={f.id}
                        className="hover:bg-slate-50/60 dark:hover:bg-slate-800/40 transition-colors"
                      >
                        <td className="p-3.5 font-medium font-mono text-slate-900 dark:text-slate-100">
                          <div className="flex items-center gap-2">
                            <Forward className="w-3.5 h-3.5 text-amber-500 flex-shrink-0" />
                            <span>{f.source_email}</span>
                            <span className="px-1.5 py-0.5 text-[10px] font-sans font-semibold bg-amber-50 text-amber-700 dark:bg-amber-950/50 dark:text-amber-300 border border-amber-200 dark:border-amber-800 rounded-md">
                              No Login
                            </span>
                          </div>
                        </td>
                        <td className="p-3.5 font-mono text-slate-700 dark:text-slate-300">
                          <div className="flex flex-wrap gap-1">
                            {f.destinations.map((dest, idx) => (
                              <span
                                key={idx}
                                className="px-2 py-0.5 rounded bg-slate-100 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 text-[11px]"
                              >
                                {dest}
                              </span>
                            ))}
                          </div>
                        </td>
                        <td className="p-3.5 text-slate-500">
                          {f.keep_copy ? 'Keep local copy' : 'Forward only'}
                        </td>
                        <td className="p-3.5">
                          <button
                            type="button"
                            onClick={() => handleToggleForwarder(f)}
                            className={`px-2 py-0.5 rounded-full text-[11px] font-semibold border transition-colors ${
                              f.enabled
                                ? 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-950/50 dark:text-emerald-300 dark:border-emerald-800'
                                : 'bg-slate-100 text-slate-500 border-slate-200 dark:bg-slate-800 dark:text-slate-400 dark:border-slate-700'
                            }`}
                          >
                            {f.enabled ? 'Active' : 'Paused'}
                          </button>
                        </td>
                        <td className="p-3.5 text-right space-x-1">
                          <button
                            type="button"
                            onClick={() => openEditForwarderModal(f)}
                            className="w-8 h-8 inline-flex items-center justify-center text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-full transition-all active:scale-95"
                            title="Edit Forwarder"
                          >
                            <Pencil className="w-4 h-4" />
                          </button>
                          <button
                            type="button"
                            onClick={() => handleDeleteForwarder(f)}
                            className="w-8 h-8 inline-flex items-center justify-center text-slate-400 hover:text-rose-600 hover:bg-rose-50 dark:hover:bg-rose-950/40 rounded-full transition-all active:scale-95"
                            title="Delete Forwarder"
                          >
                            <Trash2 className="w-4 h-4" />
                          </button>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        )}

        {/* System Storage & Cleanup */}
        {storageStats && (
          <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-2xl p-4 shadow-sm flex flex-col md:flex-row md:items-center justify-between gap-4">
            <div className="flex items-center gap-3">
              <div className="w-9 h-9 rounded-xl bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200 flex items-center justify-center flex-shrink-0">
                <HardDrive className="w-4 h-4" />
              </div>
              <div>
                <h3 className="text-xs font-bold text-slate-900 dark:text-slate-100">
                  Storage & Asset Cleanup
                </h3>
                <p className="text-[11px] text-slate-400">
                  Database:{' '}
                  <strong className="text-slate-600 dark:text-slate-300">
                    {formatBytes(storageStats.db_size_bytes)}
                  </strong>{' '}
                  · Blobs ({storageStats.blobs_file_count}):{' '}
                  <strong className="text-slate-600 dark:text-slate-300">
                    {formatBytes(storageStats.blobs_size_bytes)}
                  </strong>{' '}
                  · Orphaned:{' '}
                  <strong
                    className={
                      storageStats.orphaned_file_count > 0
                        ? 'text-amber-600 dark:text-amber-400'
                        : 'text-slate-600 dark:text-slate-300'
                    }
                  >
                    {storageStats.orphaned_file_count} ({formatBytes(storageStats.orphaned_bytes)})
                  </strong>
                </p>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                disabled={isCleaningStorage}
                onClick={() => handleCleanupStorage(0)}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-slate-100 hover:bg-slate-200 dark:bg-slate-800 dark:hover:bg-slate-700 text-slate-700 dark:text-slate-200 transition-colors disabled:opacity-50"
              >
                <Sparkles className="w-3.5 h-3.5 text-amber-500" />
                <span>Sweep Orphans & Vacuum</span>
              </button>
              {storageStats.trash_spam_count > 0 && (
                <button
                  type="button"
                  disabled={isCleaningStorage}
                  onClick={() => handleCleanupStorage(30)}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-rose-50 hover:bg-rose-100 dark:bg-rose-950/40 dark:hover:bg-rose-950/70 text-rose-700 dark:text-rose-300 border border-rose-200 dark:border-rose-800/60 transition-colors disabled:opacity-50"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                  <span>Purge Trash/Spam &gt; 30d</span>
                </button>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Add Domain Modal */}
      {isAddDomainOpen && (
        <div className="fixed inset-0 z-50 bg-slate-900/40 backdrop-blur-sm flex items-center justify-center p-4">
          <div className="bg-white dark:bg-slate-900 rounded-2xl shadow-2xl border border-slate-200 dark:border-slate-800 w-full max-w-md p-6 space-y-4">
            <div className="flex items-center justify-between pb-3 border-b border-slate-100 dark:border-slate-800">
              <h3 className="font-bold text-sm text-slate-900 dark:text-slate-100">
                Link Additional Domain
              </h3>
              <button
                type="button"
                onClick={() => setIsAddDomainOpen(false)}
                className="w-7 h-7 flex items-center justify-center text-slate-400 hover:text-slate-600 rounded-full hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {domainError && (
              <div className="p-2.5 bg-rose-50 dark:bg-rose-950/60 border border-rose-200 dark:border-rose-800 text-rose-700 dark:text-rose-300 rounded-xl text-xs">
                {domainError}
              </div>
            )}

            <form onSubmit={handleAddDomain} className="space-y-3">
              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  Domain Name
                </label>
                <input
                  type="text"
                  required
                  value={newDomainName}
                  onChange={(e) => setNewDomainName(e.target.value)}
                  placeholder="example.org"
                  className="w-full px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                />
              </div>

              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  DKIM Selector
                </label>
                <input
                  type="text"
                  value={newDomainSelector}
                  onChange={(e) => setNewDomainSelector(e.target.value)}
                  placeholder="default"
                  className="w-full px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                />
                <p className="text-[11px] text-slate-400">
                  A 2048-bit DKIM signing key will be generated automatically. View its DNS records in the DNS & Deliverability tab.
                </p>
              </div>

              <div className="pt-3 flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setIsAddDomainOpen(false)}
                  className="px-3 py-1.5 text-xs text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-lg"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  className="px-4 py-1.5 btn-primary text-xs font-medium rounded-lg shadow-sm"
                >
                  Add Domain
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Create Mailbox Modal */}
      {isCreateOpen && (
        <div className="fixed inset-0 z-50 bg-slate-900/40 backdrop-blur-sm flex items-center justify-center p-4">
          <div className="bg-white dark:bg-slate-900 rounded-2xl shadow-2xl border border-slate-200 dark:border-slate-800 w-full max-w-md p-6 space-y-4">
            <div className="flex items-center justify-between pb-3 border-b border-slate-100 dark:border-slate-800">
              <h3 className="font-bold text-sm text-slate-900 dark:text-slate-100">
                Create New Mailbox
              </h3>
              <button
                type="button"
                onClick={() => setIsCreateOpen(false)}
                className="w-7 h-7 flex items-center justify-center text-slate-400 hover:text-slate-600 rounded-full hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {createError && (
              <div className="p-2.5 bg-rose-50 dark:bg-rose-950/60 border border-rose-200 dark:border-rose-800 text-rose-700 dark:text-rose-300 rounded-xl text-xs">
                {createError}
              </div>
            )}

            <form onSubmit={handleCreateUser} className="space-y-3">
              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  Email Address
                </label>
                <div className="flex items-center gap-1.5">
                  <input
                    type="text"
                    required
                    value={newLocalPart}
                    onChange={(e) => setNewLocalPart(e.target.value)}
                    placeholder="alice"
                    className="flex-1 px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                  />
                  <span className="text-xs font-bold text-slate-400">@</span>
                  <select
                    value={newUserDomain}
                    onChange={(e) => setNewUserDomain(e.target.value)}
                    className="px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs font-mono text-slate-900 dark:text-slate-100 focus:outline-none"
                  >
                    {domains.map((d) => (
                      <option key={d.id} value={d.domain}>
                        {d.domain}
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  Display Name
                </label>
                <input
                  type="text"
                  value={newDisplayName}
                  onChange={(e) => setNewDisplayName(e.target.value)}
                  placeholder="Alice Smith"
                  className="w-full px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                />
              </div>

              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  Password
                </label>
                <input
                  type="password"
                  required
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  placeholder="••••••••"
                  className="w-full px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                />
              </div>

              <div className="pt-3 flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setIsCreateOpen(false)}
                  className="px-3 py-1.5 text-xs text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-lg"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  className="px-4 py-1.5 btn-primary text-xs font-medium rounded-lg shadow-sm"
                >
                  Create Mailbox
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Edit Account Modal */}
      {editUserModal && (
        <div className="fixed inset-0 z-50 bg-slate-900/40 backdrop-blur-sm flex items-center justify-center p-4">
          <div className="bg-white dark:bg-slate-900 rounded-2xl shadow-2xl border border-slate-200 dark:border-slate-800 w-full max-w-sm p-6 space-y-4">
            <div className="flex items-center justify-between pb-3 border-b border-slate-100 dark:border-slate-800">
              <h3 className="font-bold text-sm text-slate-900 dark:text-slate-100 truncate">
                Edit {editUserModal.email}
              </h3>
              <button
                type="button"
                onClick={() => setEditUserModal(null)}
                className="w-7 h-7 flex items-center justify-center text-slate-400 hover:text-slate-600 rounded-full hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {editUserError && (
              <div className="p-2.5 bg-rose-50 text-rose-700 rounded-xl text-xs">
                {editUserError}
              </div>
            )}

            <form onSubmit={handleUpdateUser} className="space-y-3">
              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  Display Name
                </label>
                <input
                  type="text"
                  value={editDisplayName}
                  onChange={(e) => setEditDisplayName(e.target.value)}
                  className="w-full px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                />
              </div>

              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300 flex items-center gap-1">
                  <KeyRound className="w-3 h-3" />
                  <span>New Password (leave blank to keep current)</span>
                </label>
                <input
                  type="password"
                  value={editPassword}
                  onChange={(e) => setEditPassword(e.target.value)}
                  placeholder="••••••••"
                  className="w-full px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                />
              </div>

              <div className="pt-3 flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setEditUserModal(null)}
                  className="px-3 py-1.5 text-xs text-slate-500 hover:bg-slate-100 rounded-lg"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  className="px-4 py-1.5 btn-primary text-xs font-medium rounded-lg shadow-sm"
                >
                  Save Changes
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Create / Edit Forwarder Modal */}
      {isForwarderModalOpen && (
        <div className="fixed inset-0 z-50 bg-slate-900/40 backdrop-blur-sm flex items-center justify-center p-4">
          <div className="bg-white dark:bg-slate-900 rounded-2xl shadow-2xl border border-slate-200 dark:border-slate-800 w-full max-w-md p-6 space-y-4">
            <div className="flex items-center justify-between pb-3 border-b border-slate-100 dark:border-slate-800">
              <h3 className="font-bold text-sm text-slate-900 dark:text-slate-100">
                {editingForwarder ? 'Edit Forwarder Address' : 'Create Forwarder Address'}
              </h3>
              <button
                type="button"
                onClick={() => setIsForwarderModalOpen(false)}
                className="w-7 h-7 flex items-center justify-center text-slate-400 hover:text-slate-600 rounded-full hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {fwdError && (
              <div className="p-2.5 bg-rose-50 dark:bg-rose-950/60 border border-rose-200 dark:border-rose-800 text-rose-700 dark:text-rose-300 rounded-xl text-xs">
                {fwdError}
              </div>
            )}

            <form onSubmit={handleSaveForwarder} className="space-y-3">
              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  Source Address (No Login)
                </label>
                <div className="flex items-center gap-1.5">
                  <input
                    type="text"
                    required
                    value={fwdLocalPart}
                    onChange={(e) => setFwdLocalPart(e.target.value)}
                    placeholder="sales"
                    className="flex-1 px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs text-slate-900 dark:text-slate-100 focus:outline-none"
                  />
                  <span className="text-xs font-bold text-slate-400">@</span>
                  <select
                    value={fwdDomain}
                    onChange={(e) => setFwdDomain(e.target.value)}
                    className="px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs font-mono text-slate-900 dark:text-slate-100 focus:outline-none"
                  >
                    {domains.map((d) => (
                      <option key={d.id} value={d.domain}>
                        {d.domain}
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              <div className="space-y-1">
                <label className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                  Forward To (comma or newline separated)
                </label>
                <textarea
                  rows={3}
                  required
                  value={fwdDestinations}
                  onChange={(e) => setFwdDestinations(e.target.value)}
                  placeholder="alice@domain.com, external@gmail.com"
                  className="w-full px-3 py-2 bg-slate-50 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-xl text-xs font-mono text-slate-900 dark:text-slate-100 focus:outline-none"
                />
              </div>

              <label className="flex items-center gap-2 text-xs text-slate-600 dark:text-slate-300 cursor-pointer">
                <input
                  type="checkbox"
                  checked={fwdKeepCopy}
                  onChange={(e) => setFwdKeepCopy(e.target.checked)}
                  className="rounded border-slate-300"
                />
                <span>Keep a local copy if a matching mailbox exists</span>
              </label>

              <label className="flex items-center gap-2 text-xs text-slate-600 dark:text-slate-300 cursor-pointer">
                <input
                  type="checkbox"
                  checked={fwdEnabled}
                  onChange={(e) => setFwdEnabled(e.target.checked)}
                  className="rounded border-slate-300"
                />
                <span>Forwarder enabled</span>
              </label>

              <div className="pt-3 flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setIsForwarderModalOpen(false)}
                  className="px-3 py-1.5 text-xs text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800 rounded-lg"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  className="px-4 py-1.5 btn-primary text-xs font-medium rounded-lg shadow-sm"
                >
                  {editingForwarder ? 'Save Forwarder' : 'Create Forwarder'}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
};
