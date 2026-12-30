<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { pushBackLayer } from './lib/backStack';
  import { displayBookTitle, isAudioOnlyBook, isStandalone as detectStandalone } from './lib/format';
  import { LEAVE_GUARD_COPY, leaveGuard } from './lib/leaveGuard';
  import { createLibraryStore } from './lib/libraryStore.svelte';
  import { createAppNavigation, isAudioOnlyRoute } from './lib/navigation.svelte';
  import { offline } from './lib/offline.svelte';
  import { formatAuthPageTitle, formatPageTitle, resolveKnownEntityTitle } from './lib/routeTitle';
  import { adminTabPath } from './lib/router';
  import { preferNativeShare, shareActionIcon, shareActionLabel } from './lib/share';
  import { ConfirmDialog, Icon, IconButton, focusPageHeading, type IconName } from './lib/ui';
  import EpubReader from './components/EpubReader.svelte';
  import TopBar, { resolveActiveSection } from './shell/TopBar.svelte';
  import TabBar from './shell/TabBar.svelte';
  import ManageSheet from './shell/ManageSheet.svelte';
  import AddBookDialog from './shell/AddBookDialog.svelte';
  import OfflineSheet from './shell/OfflineSheet.svelte';
  import EreaderSyncDialog from './shell/EreaderSyncDialog.svelte';
  import InstallAppDialog from './shell/InstallAppDialog.svelte';
  import AccountDialog from './shell/AccountDialog.svelte';
  import RequestsSheet from './shell/RequestsSheet.svelte';
  import ActivitySheet from './shell/ActivitySheet.svelte';
  import Toasts from './shell/Toasts.svelte';
  import AuthScreen from './screens/auth/AuthScreen.svelte';
  import AdminScreen from './screens/admin/AdminScreen.svelte';
  import ShelfScreen from './screens/shelf/ShelfScreen.svelte';
  import SeriesScreen from './screens/shelf/SeriesScreen.svelte';
  import AuthorsScreen from './screens/shelf/AuthorsScreen.svelte';
  import CollectionsScreen from './screens/shelf/CollectionsScreen.svelte';
  import BookScreen from './screens/book/BookScreen.svelte';
  import PlayerScreen from './screens/player/PlayerScreen.svelte';
  import SeriesDetailScreen from './screens/detail/SeriesDetailScreen.svelte';
  import AuthorDetailScreen from './screens/detail/AuthorDetailScreen.svelte';
  import CollectionDetailScreen from './screens/detail/CollectionDetailScreen.svelte';
  import ManageBookScreen from './screens/manage/ManageBookScreen.svelte';
  import ManageAudioScreen from './screens/manage/ManageAudioScreen.svelte';
  import SeriesManageScreen from './screens/organize/SeriesManageScreen.svelte';
  import CollectionManageScreen from './screens/organize/CollectionManageScreen.svelte';
  import AuthorManageScreen from './screens/organize/AuthorManageScreen.svelte';
  import StudioScreen from './screens/studio/StudioScreen.svelte';

  let shellEl = $state<HTMLElement | null>(null);
  let mainPageEl = $state<HTMLElement | null>(null);

  let jobsOpen = $state(false);
  let requestsOpen = $state(false);
  let offlineOpen = $state(false);
  let installOpen = $state(false);
  let syncOpen = $state(false);
  let accountOpen = $state(false);
  let invitePurpose = $state<'invite' | 'reset' | undefined>(undefined);
  let addBookOpen = $state(false);
  let pendingDropFiles = $state<File[] | null>(null);
  let shelfChoosing = $state(false);
  let manageOpen = $state(false);

  let deferredInstallPrompt = $state<any>(null);
  let isStandalone = $state(false);
  let toasts = $state<Array<{ id: number; msg: string; isErr: boolean }>>([]);
  let toastSeq = 0;

  let isDesktop = $state(
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(min-width: 960px)').matches
      : false
  );

  let bookScreenRef = $state<BookScreen | null>(null);
  let manageBookRef = $state<ManageBookScreen | null>(null);
  let manageAudioRef = $state<ManageAudioScreen | null>(null);
  let seriesScreenRef = $state<SeriesDetailScreen | null>(null);
  let collectionScreenRef = $state<CollectionDetailScreen | null>(null);
  let authorScreenRef = $state<AuthorDetailScreen | null>(null);
  let seriesManageRef = $state<SeriesManageScreen | null>(null);
  let collectionManageRef = $state<CollectionManageScreen | null>(null);
  let authorManageRef = $state<AuthorManageScreen | null>(null);
  let studioRef = $state<StudioScreen | null>(null);
  let epubReaderRef = $state<EpubReader | null>(null);
  let playerRef = $state<PlayerScreen | null>(null);
  let requestsRef = $state<RequestsSheet | null>(null);
  let adminRef = $state<AdminScreen | null>(null);

  let bookSheetOpen = $state(false);
  let bookSheetPendingMatches = $state(0);
  let bookSheetReady = $state(false);
  let playerChapterCount = $state(0);
  let playerChaptersOpen = $state(false);
  let playerChromeReady = $state(false);
  let detailCanManage = $state(false);
  let detailCanShare = $state(false);

  const detailNativeShare = preferNativeShare();
  const detailShareLabel = shareActionLabel(detailNativeShare);
  const detailShareIcon = shareActionIcon(detailNativeShare);

  function notify(msg: string, isErr = false) {
    const id = ++toastSeq;
    toasts = [...toasts, { id, msg, isErr }];
    setTimeout(() => {
      toasts = toasts.filter((t) => t.id !== id);
    }, 4000);
  }

  function reloadActiveBook() {
    bookScreenRef?.reload();
    manageBookRef?.reload();
    manageAudioRef?.reload();
  }

  function reloadActiveDetail(
    bookSlug?: string,
    opts?: { force?: boolean; skipManage?: boolean }
  ) {
    const r = nav.route;
    if (r.name === 'series') {
      if (!opts?.skipManage) seriesManageRef?.reload();
      if (!bookSlug || seriesScreenRef?.containsBook(bookSlug)) {
        seriesScreenRef?.reload(opts);
      }
    } else if (r.name === 'collection') {
      if (!opts?.skipManage) collectionManageRef?.reload();
      if (!bookSlug || collectionScreenRef?.containsBook(bookSlug)) {
        collectionScreenRef?.reload(opts);
      }
    } else if (r.name === 'author') {
      if (!opts?.skipManage) authorManageRef?.reload();
      if (!bookSlug || authorScreenRef?.containsBook(bookSlug)) {
        authorScreenRef?.reload(opts);
      }
    }
  }

  const nav = createAppNavigation({
    getBookBySlug: (slug) => library.books.find((item) => item.slug === slug) ?? null,
    isSlugInUse: (kind, slug) => library.isSlugInUse(kind, slug),
    onSlugRenamedLocal: (kind, from, to) => library.applyLocalSlugRename(kind, from, to),
    onReturnedToShelf: () => void library.refreshBooks(),
    getShellEl: () => shellEl,
    getMainPageEl: () => mainPageEl,
    isQuietReaderRoute: () => isQuietReaderRoute,
  });

  const library = createLibraryStore({
    getRoute: () => nav.route,
    onNotify: notify,
    isLibrariesOpen: () => nav.route.name === 'admin' && nav.route.tab === 'libraries',
    isOrganizeOpen: () => nav.route.name === 'admin' && nav.route.tab === 'organize',
    isRequestsOpen: () => requestsOpen || (nav.route.name === 'admin' && nav.route.tab === 'people'),
    onReloadActiveBook: reloadActiveBook,
    onReloadActiveDetail: reloadActiveDetail,
    onReloadStudio: () => studioRef?.reload(),
    onReaderJobUpdate: (job) => epubReaderRef?.handleJobUpdate(job),
    onReaderChapterRendered: (ch) => epubReaderRef?.handleChapterRendered(ch),
    onExternalProgress: (progress) => {
      epubReaderRef?.syncExternalProgress(progress);
      playerRef?.syncExternalProgress(progress);
    },
    onLibrariesScanProgress: (d) => adminRef?.handleScanProgress(d),
    onLibrariesReload: () => adminRef?.reloadLibraries(true),
    onOrganizeReload: () => adminRef?.reloadOrganize(true),
    onRequestsReload: () => {
      requestsRef?.reload();
      adminRef?.reloadPeople(true);
    },
    onAdminOverviewReload: () => adminRef?.reloadOverview(true),
    onAuthExpired: () => {
      if (nav.route.name !== 'invite') {
        nav.replaceCurrentRoute('/');
      }
    },
  });

  let route = $derived(nav.route);
  let activeDownloads = $derived(Object.values(offline.activeDownloads));
  let activeDownload = $derived(activeDownloads[0] ?? null);
  let activeSection = $derived(resolveActiveSection(route, nav.bookReturnPath));
  let showOfflineStatus = $derived(
    !library.authExpired &&
      offline.supported &&
      (offline.isOffline || activeDownloads.length > 0 || offline.pendingSyncCount > 0)
  );

  let isAuthSurface = $derived(
    route.name === 'invite' || library.authGate !== 'none'
  );

  $effect(() => {
    if (library.authExpired || isAuthSurface) {
      offlineOpen = false;
      syncOpen = false;
      accountOpen = false;
      installOpen = false;
      requestsOpen = false;
      addBookOpen = false;
      pendingDropFiles = null;
      jobsOpen = false;
      manageOpen = false;
    }
  });

  let activeReadBook = $derived.by(() => {
    if (route.name !== 'read') return null;
    const readSlug = route.slug;
    return library.books.find((b) => b.slug === readSlug) || null;
  });
  let activeReadAudioOnly = $derived(
    isAudioOnlyRoute(route, activeReadBook, nav.isListenRoute)
  );

  let isQuietBookRoute = $derived(route.name === 'book' && !route.manage);
  let isQuietBookManageRoute = $derived(
    route.name === 'book' && Boolean(route.manage) && !nav.isBookManageAudio
  );
  let isQuietBookManageAudioRoute = $derived(
    route.name === 'book' && Boolean(route.manage) && nav.isBookManageAudio
  );
  let isQuietSeriesManageRoute = $derived(route.name === 'series' && Boolean(route.manage));
  let isQuietAuthorManageRoute = $derived(route.name === 'author' && Boolean(route.manage));
  let isQuietCollectionManageRoute = $derived(route.name === 'collection' && Boolean(route.manage));
  let isQuietPlayerRoute = $derived(
    route.name === 'read' && (library.booksLoaded || Boolean(activeReadBook)) && activeReadAudioOnly
  );
  let isQuietReaderRoute = $derived(
    route.name === 'read' && (library.booksLoaded || Boolean(activeReadBook)) && !activeReadAudioOnly
  );
  let isReadLoading = $derived(route.name === 'read' && !library.booksLoaded && !activeReadBook);
  let showTabBar = $derived(route.name !== 'read' && route.name !== 'studio');

  interface PhoneTopBarConfig {
    backLabel: string;
    onBack: () => void;
    share?: { onclick: () => void };
    action?: {
      icon: IconName;
      label: string;
      ariaLabel?: string;
      hasPopup?: boolean;
      expanded?: boolean;
      attentionDot?: boolean;
      onclick: () => void;
    };
  }

  let phoneTopBar = $derived.by<PhoneTopBarConfig | null>(() => {
    if (isDesktop) return null;
    const r = route;

    if (r.name === 'admin') {
      return {
        backLabel: 'Library',
        onBack: () => nav.guardedGoBack('/'),
      };
    }

    if (isQuietBookRoute) {
      return {
        backLabel: nav.bookReturnLabel,
        onBack: () => nav.goBack(nav.bookReturnPath),
        action: bookSheetReady
          ? {
              icon: library.isAdmin ? 'sliders' : 'more',
              label: library.isAdmin ? 'Manage book' : 'More',
              ariaLabel:
                bookSheetPendingMatches > 0
                  ? `${library.isAdmin ? 'Manage book' : 'More'}, ${bookSheetPendingMatches} suggested ${bookSheetPendingMatches === 1 ? 'match' : 'matches'}`
                  : undefined,
              hasPopup: true,
              expanded: bookSheetOpen,
              attentionDot: bookSheetPendingMatches > 0,
              onclick: () => bookScreenRef?.openSheet(),
            }
          : undefined,
      };
    }

    if (isQuietBookManageRoute && r.name === 'book') {
      const s = r.slug;
      return {
        backLabel: 'Book',
        onBack: () => nav.guardedGoBack(`/books/${encodeURIComponent(s)}`),
      };
    }

    if (isQuietBookManageAudioRoute && r.name === 'book') {
      const s = r.slug;
      return {
        backLabel: nav.audioReturnTarget?.label ?? 'Book settings',
        onBack: () =>
          nav.guardedGoBack(
            nav.audioReturnTarget?.path ?? `/books/${encodeURIComponent(s)}/manage`
          ),
      };
    }

    if (r.name === 'studio') {
      const s = r.slug;
      return {
        backLabel: nav.studioReturnTarget?.label ?? 'Narration and audio',
        onBack: () =>
          nav.guardedGoBack(
            nav.studioReturnTarget?.path ?? `/books/${encodeURIComponent(s)}/manage/audio`
          ),
      };
    }

    if (isQuietSeriesManageRoute && r.name === 'series') {
      const s = r.slug;
      return {
        backLabel: 'Series',
        onBack: () => nav.guardedGoBack(`/series/${encodeURIComponent(s)}`),
      };
    }
    if (isQuietCollectionManageRoute && r.name === 'collection') {
      const s = r.slug;
      return {
        backLabel: 'Collection',
        onBack: () => nav.guardedGoBack(`/collections/${encodeURIComponent(s)}`),
      };
    }
    if (isQuietAuthorManageRoute && r.name === 'author') {
      const s = r.slug;
      return {
        backLabel: 'Author',
        onBack: () => nav.guardedGoBack(`/authors/${encodeURIComponent(s)}`),
      };
    }

    if (isQuietPlayerRoute && r.name === 'read') {
      const s = r.slug;
      return {
        backLabel: 'Book',
        onBack: () => nav.goBack(`/books/${encodeURIComponent(s)}`),
        action:
          playerChromeReady && playerChapterCount > 0
            ? {
                icon: 'list',
                label: 'Chapters',
                hasPopup: true,
                expanded: playerChaptersOpen,
                onclick: () => playerRef?.openChapters(),
              }
            : undefined,
      };
    }

    if (r.name === 'series' && !r.manage) {
      const s = r.slug;
      return {
        backLabel: nav.seriesReturnLabel,
        onBack: () => nav.goBack(nav.seriesReturnPath),
        share: detailCanShare ? { onclick: () => void seriesScreenRef?.shareCurrent() } : undefined,
        action: detailCanManage
          ? {
              icon: 'organize',
              label: 'Organize series',
              onclick: () => nav.navigate(`/series/${encodeURIComponent(s)}/manage`),
            }
          : undefined,
      };
    }

    if (r.name === 'author' && !r.manage) {
      const s = r.slug;
      return {
        backLabel: nav.authorReturnLabel,
        onBack: () => nav.goBack(nav.authorReturnPath),
        share: detailCanShare ? { onclick: () => void authorScreenRef?.shareCurrent() } : undefined,
        action: detailCanManage
          ? {
              icon: 'pencil',
              label: 'Edit author',
              onclick: () => nav.navigate(`/authors/${encodeURIComponent(s)}/manage`),
            }
          : undefined,
      };
    }

    if (r.name === 'collection' && !r.manage) {
      const s = r.slug;
      return {
        backLabel: nav.collectionReturnLabel,
        onBack: () => nav.goBack(nav.collectionReturnPath),
        share: detailCanShare
          ? { onclick: () => void collectionScreenRef?.shareCurrent() }
          : undefined,
        action: detailCanManage
          ? {
              icon: 'pencil',
              label: 'Edit collection',
              onclick: () => nav.navigate(`/collections/${encodeURIComponent(s)}/manage`),
            }
          : undefined,
      };
    }

    return null;
  });

  let pageTitle = $derived.by(() => {
    if (route.name === 'invite') return formatAuthPageTitle('invite', invitePurpose);
    if (library.authGate !== 'none') return formatAuthPageTitle(library.authGate);
    const entityName = resolveKnownEntityTitle(route, {
      books: library.books,
      seriesList: library.seriesList,
      authorsList: library.authorsList,
      collectionsList: library.collectionsList,
      loadedEntity: nav.loadedEntityTitle,
      formatBookTitle: (b) => displayBookTitle(b.title, b.subtitle, b.series),
    });
    return formatPageTitle(route, {
      isBookManageAudio: nav.isBookManageAudio,
      isAudioOnly: activeReadAudioOnly,
      entityName,
    });
  });

  $effect(() => {
    if (typeof document !== 'undefined') {
      document.title = pageTitle;
    }
  });

  $effect(() => {
    if (isAuthSurface || library.authExpired) return;
    if (!(library.meta !== null || library.booksLoaded) || library.isAdmin) return;
    if (route.name === 'admin') {
      nav.replaceCurrentRoute('/');
    } else if (route.name === 'book' && route.manage) {
      nav.replaceCurrentRoute(`/books/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'studio') {
      nav.replaceCurrentRoute(`/books/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'series' && route.manage) {
      nav.replaceCurrentRoute(`/series/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'author' && route.manage) {
      nav.replaceCurrentRoute(`/authors/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'collection' && route.manage) {
      const colSlug = route.slug;
      const known = library.collectionsList.find((c) => c.slug === colSlug);
      if (known && !known.can_edit) {
        nav.replaceCurrentRoute(`/collections/${encodeURIComponent(colSlug)}`);
      }
    }
  });

  function openAddBook(files?: File[]) {
    pendingDropFiles = files && files.length > 0 ? files : null;
    addBookOpen = true;
  }

  function enterChooseBooks() {
    if (!library.isAdmin || offline.isOffline) return;
    if (route.name !== 'shelf' || route.tab !== 'library') {
      leaveGuard.requestLeave(() => {
        nav.navigate('/');
        shelfChoosing = true;
      });
      return;
    }
    shelfChoosing = true;
  }

  $effect(() => {
    if (!shelfChoosing) return;
    return pushBackLayer(() => (shelfChoosing = false));
  });

  $effect(() => {
    if (
      shelfChoosing &&
      (route.name !== 'shelf' || route.tab !== 'library' || !library.isAdmin || offline.isOffline)
    ) {
      shelfChoosing = false;
    }
  });

  onMount(() => {
    const cleanupNav = nav.mount();
    const cleanupLibrary = library.mount();

    const desktopMq = window.matchMedia('(min-width: 960px)');
    isDesktop = desktopMq.matches;
    const onDesktopMq = (e: MediaQueryListEvent) => {
      isDesktop = e.matches;
    };
    desktopMq.addEventListener('change', onDesktopMq);

    isStandalone = detectStandalone();

    const onBeforeInstall = (e: Event) => {
      e.preventDefault();
      deferredInstallPrompt = e;
    };
    const onInstalled = () => {
      isStandalone = true;
      deferredInstallPrompt = null;
      installOpen = false;
      notify('Varrovox installed!');
    };
    window.addEventListener('beforeinstallprompt', onBeforeInstall);
    window.addEventListener('appinstalled', onInstalled);

    return () => {
      cleanupNav();
      cleanupLibrary();
      desktopMq.removeEventListener('change', onDesktopMq);
      window.removeEventListener('beforeinstallprompt', onBeforeInstall);
      window.removeEventListener('appinstalled', onInstalled);
    };
  });

  async function handleLocalAuthenticated(fromInvite = false) {
    if (fromInvite) {
      library.clearSessionMemory();
      nav.replaceCurrentRoute('/');
    }
    await library.completeLocalAuth();
    await tick();
    focusPageHeading(mainPageEl, false);
  }

  function handleBackFromInvite() {
    nav.replaceCurrentRoute('/');
    if (!library.currentUser && library.authGate === 'loading') {
      void library.refreshAll(false);
    }
  }

  function handleSignOut() {
    leaveGuard.requestLeave(() => {
      void library.signOut().then((serverCleared) => {
        nav.replaceCurrentRoute('/');
        notify(
          serverCleared
            ? 'Signed out'
            : 'Signed out on this device — session will clear when back online'
        );
      });
    });
  }

  async function triggerNativeInstall() {
    if (!deferredInstallPrompt) return;
    deferredInstallPrompt.prompt();
    const choice = await deferredInstallPrompt.userChoice;
    if (choice?.outcome === 'accepted') {
      deferredInstallPrompt = null;
    }
  }
</script>

{#snippet phoneLeading()}
  {#if phoneTopBar}
    <button type="button" class="qs-book-back" onclick={phoneTopBar.onBack}>
      <Icon name="arrow-left" size="md" />
      <span>{phoneTopBar.backLabel}</span>
    </button>
  {/if}
{/snippet}

{#snippet phoneTrailing()}
  {#if phoneTopBar && (phoneTopBar.share || phoneTopBar.action)}
    <div class={phoneTopBar.share ? 'qs-detail-trailing' : undefined}>
      {#if phoneTopBar.share}
        <IconButton
          icon={detailShareIcon}
          label={detailShareLabel}
          variant="ghost"
          onclick={phoneTopBar.share.onclick}
        />
      {/if}
      {#if phoneTopBar.action}
        {@const act = phoneTopBar.action}
        <button
          type="button"
          class="qs-book-manage"
          aria-haspopup={act.hasPopup ? 'dialog' : undefined}
          aria-expanded={act.hasPopup ? act.expanded : undefined}
          aria-label={act.ariaLabel}
          onclick={act.onclick}
        >
          {#if act.attentionDot}
            <span class="qs-book-manage-icon">
              <Icon name={act.icon} size="md" />
              <span class="qs-book-attention-dot" aria-hidden="true"></span>
            </span>
          {:else}
            <Icon name={act.icon} size="md" />
          {/if}
          <span>{act.label}</span>
        </button>
      {/if}
    </div>
  {/if}
{/snippet}

<div class="qs-shell" bind:this={shellEl}>
  {#if route.name === 'invite'}
    <AuthScreen
      mode="invite"
      inviteToken={route.token}
      signedInUserLabel={library.currentUser
        ? library.currentUser.display_name || library.currentUser.id
        : ''}
      onInvitePurposeChange={(p) => (invitePurpose = p)}
      onAuthenticated={() => handleLocalAuthenticated(true)}
      onBackToSignIn={handleBackFromInvite}
    />
  {:else if library.authGate === 'loading'}
    <main class="qs-auth-loading" aria-busy="true">
      <p class="qs-read-loading">Loading…</p>
    </main>
  {:else if library.authGate === 'setup' || library.authGate === 'login' || library.authGate === 'recovery'}
    <AuthScreen
      mode={library.authGate}
      canMigrateDefault={library.canMigrateDefault}
      onAuthenticated={() => handleLocalAuthenticated(false)}
    />
  {:else}
  {#if !isQuietReaderRoute}
    <TopBar
      {activeSection}
      isAdmin={library.isAdmin}
      isAdminRoute={route.name === 'admin'}
      {isDesktop}
      authExpired={library.authExpired}
      {manageOpen}
      failedJobs={library.failedJobs}
      pendingRequests={library.pendingRequests}
      pendingMatches={library.pendingMatches}
      unresolvedFlags={library.unresolvedFlags}
      {showOfflineStatus}
      isOffline={offline.isOffline}
      hasActiveDownload={activeDownloads.length > 0}
      savingCompleted={activeDownload?.completedChapters ?? 0}
      savingTotal={activeDownload?.totalChapters ?? 0}
      hasActiveJob={!offline.isOffline && library.activeJobs.length > 0}
      activeJobLabel={library.activeJobLabel}
      activeJobPct={library.activeJobPct}
      onNavigate={nav.guardedNavigate}
      onOpenOffline={() => (offlineOpen = true)}
      onOpenJobs={() => {
        if (library.isAdmin) nav.guardedNavigate('/admin/jobs');
        else jobsOpen = true;
      }}
      onOpenManage={() => (manageOpen = true)}
      leading={phoneTopBar ? phoneLeading : undefined}
      trailing={phoneTopBar && (phoneTopBar.share || phoneTopBar.action) ? phoneTrailing : undefined}
    />
  {/if}

  {#if isQuietReaderRoute && route.name === 'read'}
    {@const activeSlug = route.slug}
    <!-- Remount per book: the reader loads its book once on mount, so reusing the instance
         would keep showing the old book and save its position under the new slug -->
    {#key activeSlug}
      <EpubReader
        bind:this={epubReaderRef}
        slug={activeSlug}
        initialChapterFile={route.file}
        isAdmin={library.isAdmin}
        currentUserId={library.currentUser?.id || 'default'}
        onBack={() => nav.goBack(`/books/${encodeURIComponent(activeSlug)}`)}
        onSwitchToPlayer={() =>
          nav.replaceCurrentRoute(`/books/${encodeURIComponent(activeSlug)}/player`, true)
        }
        onNotify={notify}
      />
    {/key}
  {:else}
    <main class="qs-page" bind:this={mainPageEl}>
      <div class="qs-container">
        {#if isReadLoading}
          <p class="qs-read-loading">Loading book…</p>
        {:else if route.name === 'read'}
          {@const activeSlug = route.slug}
          {@const canReadAlong = Boolean(activeReadBook && !isAudioOnlyBook(activeReadBook))}
          {#key activeSlug}
            <PlayerScreen
              bind:this={playerRef}
              slug={activeSlug}
              initialChapterFile={route.file}
              explicitPlayerMode={route.mode === 'player'}
              onBack={() => nav.goBack(`/books/${encodeURIComponent(activeSlug)}`)}
              onSwitchToReader={canReadAlong
                ? () =>
                    nav.replaceCurrentRoute(`/books/${encodeURIComponent(activeSlug)}/listen`, false)
                : undefined}
              onNotify={notify}
              onChromeChange={({ chapterCount, chaptersOpen: chOpen, ready }) => {
                playerChapterCount = chapterCount;
                playerChaptersOpen = chOpen;
                playerChromeReady = ready;
              }}
            />
          {/key}
        {:else if route.name === 'admin'}
          {#if library.isAdmin}
            <AdminScreen
              bind:this={adminRef}
              tab={route.tab}
              isOffline={offline.isOffline}
              authExpired={library.authExpired}
              meta={library.meta}
              jobs={library.jobs}
              books={library.books}
              seriesList={library.seriesList}
              currentUserId={library.currentUser?.id || 'default'}
              failedJobsCount={library.failedJobs}
              activeJobsCount={library.activeJobs.length}
              activeEnrichJob={library.activeEnrichJob}
              pendingRequests={library.pendingRequests}
              pendingMatches={library.pendingMatches}
              unresolvedFlags={library.unresolvedFlags}
              remoteWorkers={library.remoteWorkers}
              rescanning={library.rescanning}
              activeGutenbergImports={library.activeGutenbergImports}
              activeRequestImports={library.activeRequestImports}
              onSwitchTab={(nextTab) => nav.replaceCurrentRoute(adminTabPath(nextTab), false)}
              onSelectTab={(nextTab) => nav.guardedNavigate(adminTabPath(nextTab))}
              onNavigate={nav.guardedNavigate}
              onOpenAddBook={() => openAddBook()}
              onRescan={library.rescanLibrary}
              onReconnect={library.handleReconnect}
              onImportGutenberg={library.startGutenbergImport}
              onJobCreated={library.upsertJob}
              onJobRemoved={library.handleJobRemoved}
              onJobsCleared={library.handleJobsCleared}
              onQueuedCancelled={library.handleQueuedCancelled}
              onMatchesChanged={(n) => {
                library.pendingMatches = n;
              }}
              onRequestsCountChange={(n) => {
                library.pendingRequests = n;
              }}
              onFlagsCountChange={(n) => {
                library.unresolvedFlags = n;
              }}
              onLibraryChanged={library.handleOrganizationChanged}
              onNotify={notify}
            />
          {:else if !library.meta && !library.booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'studio'}
          {@const activeStudioSlug = route.slug}
          {#if library.isAdmin}
            {#key activeStudioSlug}
              <StudioScreen
                bind:this={studioRef}
                slug={activeStudioSlug}
                meta={library.meta}
                jobs={library.jobs}
                backLabel={nav.studioReturnTarget?.label ?? 'Narration and audio'}
                onBack={() =>
                  nav.guardedGoBack(
                    nav.studioReturnTarget?.path ??
                      `/books/${encodeURIComponent(activeStudioSlug)}/manage/audio`
                  )
                }
                onOpenBook={(s) => nav.guardedNavigate(`/books/${encodeURIComponent(s)}`)}
                onOpenAudio={(s) => nav.guardedGoBack(`/books/${encodeURIComponent(s)}/manage/audio`)}
                onBackToLibrary={() => nav.guardedNavigate('/')}
                onJobCreated={library.upsertJob}
                onNotify={notify}
              />
            {/key}
          {:else if !library.meta && !library.booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'book' && isQuietBookManageAudioRoute}
          {@const activeAudioSlug = route.slug}
          {#if library.isAdmin}
            {#key nav.currentNavPos}
              <ManageAudioScreen
                bind:this={manageAudioRef}
                slug={activeAudioSlug}
                meta={library.meta}
                jobs={library.jobs}
                backLabel={nav.audioReturnTarget?.label ?? 'Book settings'}
                onBack={() =>
                  nav.guardedGoBack(
                    nav.audioReturnTarget?.path ??
                      `/books/${encodeURIComponent(activeAudioSlug)}/manage`
                  )
                }
                onOpenBook={(s) => nav.guardedNavigate(`/books/${encodeURIComponent(s)}`)}
                onOpenManageAudio={(s) => {
                  leaveGuard.clearAllForProgrammaticExit();
                  nav.navigate(`/books/${encodeURIComponent(s)}/manage/audio`);
                }}
                onOpenStudio={(s) => nav.guardedGoBack(`/books/${encodeURIComponent(s)}/studio`)}
                onRemovedToLibrary={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  nav.replaceRouteAfterDialog('/', `/books/${encodeURIComponent(activeAudioSlug)}`);
                }}
                onJobCreated={library.upsertJob}
                onOrganizationChanged={library.handleOrganizationChanged}
                onNotify={notify}
              />
            {/key}
          {:else if !library.meta && !library.booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'book' && isQuietBookManageRoute}
          {@const activeManageSlug = route.slug}
          {#if library.isAdmin}
            {#key nav.currentNavPos}
              <ManageBookScreen
                bind:this={manageBookRef}
                slug={activeManageSlug}
                meta={library.meta}
                allSeries={library.seriesList}
                allGenres={library.allGenres}
                jobs={library.jobs}
                onBack={() => nav.guardedGoBack(`/books/${encodeURIComponent(activeManageSlug)}`)}
                onOpenBook={(s) => nav.guardedNavigate(`/books/${encodeURIComponent(s)}`)}
                onOpenManageBook={(s) => {
                  leaveGuard.clearAllForProgrammaticExit();
                  nav.navigate(`/books/${encodeURIComponent(s)}/manage`);
                }}
                onOpenAudio={(s) => nav.guardedNavigate(`/books/${encodeURIComponent(s)}/manage/audio`)}
                onOpenStudio={(s) => nav.guardedGoBack(`/books/${encodeURIComponent(s)}/studio`)}
                onRemovedToLibrary={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  nav.replaceRouteAfterDialog('/', `/books/${encodeURIComponent(activeManageSlug)}`);
                }}
                onJobCreated={library.upsertJob}
                onOrganizationChanged={library.handleOrganizationChanged}
                onNotify={notify}
              />
            {/key}
          {:else if !library.meta && !library.booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'book'}
          {@const activeBookSlug = route.slug}
          {#key nav.currentNavPos}
            <BookScreen
              bind:this={bookScreenRef}
              slug={activeBookSlug}
              isAdmin={library.isAdmin}
              voices={library.meta?.voices || []}
              allCollections={library.collectionsList}
              jobs={library.jobs}
              onBack={() => nav.goBack(nav.bookReturnPath)}
              onOpenBook={(s) => nav.navigate(`/books/${encodeURIComponent(s)}`)}
              onOpenSeries={(s) => nav.navigate(`/series/${encodeURIComponent(s)}`)}
              onOpenCollection={(s) => nav.navigate(`/collections/${encodeURIComponent(s)}`)}
              onOpenAuthor={(s) => nav.navigate(`/authors/${encodeURIComponent(s)}`)}
              onOpenGenre={(g) => nav.navigate(`/?genre=${encodeURIComponent(g)}`)}
              onOpenListen={(s, f) =>
                nav.navigate(
                  f
                    ? `/books/${encodeURIComponent(s)}/listen/${encodeURIComponent(f)}`
                    : `/books/${encodeURIComponent(s)}/listen`
                )
              }
              onOpenPlayer={(s, f) =>
                nav.navigate(
                  f
                    ? `/books/${encodeURIComponent(s)}/player/${encodeURIComponent(f)}`
                    : `/books/${encodeURIComponent(s)}/player`
                )
              }
              onOpenBookSettings={(s) => nav.navigate(`/books/${encodeURIComponent(s)}/manage`)}
              onOpenAudio={(s) => nav.navigate(`/books/${encodeURIComponent(s)}/manage/audio`)}
              onOpenStudio={(s) => nav.navigate(`/books/${encodeURIComponent(s)}/studio`)}
              onJobCreated={library.upsertJob}
              onProgressChanged={() => library.handleBookProgressChanged(activeBookSlug)}
              onOrganizationChanged={library.handleOrganizationChanged}
              onNotify={notify}
              onSheetMetaChange={({ sheetOpen: open, pendingMatches: matches, ready }) => {
                bookSheetOpen = open;
                bookSheetPendingMatches = matches;
                bookSheetReady = ready;
              }}
              onContentReady={nav.handleAsyncContentReady}
            />
          {/key}
        {:else if route.name === 'series' && isQuietSeriesManageRoute}
          {@const activeSeriesSlug = route.slug}
          {#if library.isAdmin}
            {#key nav.currentNavPos}
              <SeriesManageScreen
                bind:this={seriesManageRef}
                slug={activeSeriesSlug}
                meta={library.meta}
                allBooks={library.books}
                allSeries={library.seriesList}
                allCollections={library.collectionsList}
                jobs={library.jobs}
                onBack={() => nav.guardedGoBack(`/series/${encodeURIComponent(activeSeriesSlug)}`)}
                onOpenSeries={(s) => nav.guardedNavigate(`/series/${encodeURIComponent(s)}`)}
                onSlugChanged={(next) => nav.handleSlugRenamed('series', activeSeriesSlug, next)}
                onDeletedToList={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  nav.replaceRouteAfterDialog(
                    '/series',
                    `/series/${encodeURIComponent(activeSeriesSlug)}`
                  );
                }}
                onJobCreated={library.upsertJob}
                onOrganizationChanged={() =>
                  library.handleOrganizationChanged({ skipActiveManageReload: true })
                }
                onNotify={notify}
              />
            {/key}
          {:else if !library.meta && !library.booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'series'}
          {#key nav.currentNavPos}
            <SeriesDetailScreen
              bind:this={seriesScreenRef}
              slug={route.slug}
              books={library.books}
              isAdmin={library.isAdmin}
              navPos={nav.currentNavPos}
              restoreViewState={nav.arrivalKind === 'history'}
              onBack={() => nav.goBack(nav.seriesReturnPath)}
              onOpenBook={(s) => nav.navigate(`/books/${encodeURIComponent(s)}`)}
              onResumeBook={(s) => nav.navigate(`/books/${encodeURIComponent(s)}/listen`)}
              onOpenCollection={(s) => nav.navigate(`/collections/${encodeURIComponent(s)}`)}
              onOpenManage={(s) => nav.navigate(`/series/${encodeURIComponent(s)}/manage`)}
              onChromeChange={({ canManage, canShare }) => {
                detailCanManage = canManage;
                detailCanShare = canShare;
              }}
              onContentReady={nav.handleAsyncContentReady}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'author' && isQuietAuthorManageRoute}
          {@const activeAuthorSlug = route.slug}
          {#if library.isAdmin}
            {#key nav.currentNavPos}
              <AuthorManageScreen
                bind:this={authorManageRef}
                slug={activeAuthorSlug}
                allAuthors={library.authorsList}
                onBack={() => nav.guardedGoBack(`/authors/${encodeURIComponent(activeAuthorSlug)}`)}
                onOpenAuthor={(s) => nav.guardedNavigate(`/authors/${encodeURIComponent(s)}`)}
                onSlugChanged={(next) => nav.handleSlugRenamed('authors', activeAuthorSlug, next)}
                onDeletedToList={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  nav.replaceRouteAfterDialog(
                    '/authors',
                    `/authors/${encodeURIComponent(activeAuthorSlug)}`
                  );
                }}
                onOrganizationChanged={() =>
                  library.handleOrganizationChanged({ skipActiveManageReload: true })
                }
                onNotify={notify}
              />
            {/key}
          {:else if !library.meta && !library.booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'author'}
          {#key nav.currentNavPos}
            <AuthorDetailScreen
              bind:this={authorScreenRef}
              slug={route.slug}
              books={library.books}
              isAdmin={library.isAdmin}
              navPos={nav.currentNavPos}
              restoreViewState={nav.arrivalKind === 'history'}
              onBack={() => nav.goBack(nav.authorReturnPath)}
              onOpenBook={(s) => nav.navigate(`/books/${encodeURIComponent(s)}`)}
              onOpenSeries={(s) => nav.navigate(`/series/${encodeURIComponent(s)}`)}
              onOpenManage={(s) => nav.navigate(`/authors/${encodeURIComponent(s)}/manage`)}
              onChromeChange={({ canManage, canShare }) => {
                detailCanManage = canManage;
                detailCanShare = canShare;
              }}
              onContentReady={nav.handleAsyncContentReady}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'collection' && isQuietCollectionManageRoute}
          {@const activeColSlug = route.slug}
          {@const knownCol = library.collectionsList.find((c) => c.slug === activeColSlug)}
          {#if library.isAdmin || knownCol?.can_edit !== false}
            {#if library.meta !== null || library.booksLoaded}
              {#key nav.currentNavPos}
                <CollectionManageScreen
                  bind:this={collectionManageRef}
                  slug={activeColSlug}
                  isAdmin={library.isAdmin}
                  meta={library.meta}
                  allBooks={library.books}
                  allSeries={library.seriesList}
                  onBack={() =>
                    nav.guardedGoBack(`/collections/${encodeURIComponent(activeColSlug)}`)
                  }
                  onOpenCollection={(s) =>
                    nav.guardedNavigate(`/collections/${encodeURIComponent(s)}`)
                  }
                  onSlugChanged={(next) =>
                    nav.handleSlugRenamed('collections', activeColSlug, next)
                  }
                  onDeletedToList={() => {
                    leaveGuard.clearAllForProgrammaticExit();
                    nav.replaceRouteAfterDialog(
                      '/collections',
                      `/collections/${encodeURIComponent(activeColSlug)}`
                    );
                  }}
                  onForbidden={() =>
                    nav.replaceCurrentRoute(`/collections/${encodeURIComponent(activeColSlug)}`)
                  }
                  onOrganizationChanged={() =>
                    library.handleOrganizationChanged({ skipActiveManageReload: true })
                  }
                  onNotify={notify}
                />
              {/key}
            {:else}
              <p class="qs-read-loading">Loading…</p>
            {/if}
          {/if}
        {:else if route.name === 'collection'}
          {#key nav.currentNavPos}
            <CollectionDetailScreen
              bind:this={collectionScreenRef}
              slug={route.slug}
              books={library.books}
              navPos={nav.currentNavPos}
              restoreViewState={nav.arrivalKind === 'history'}
              onBack={() => nav.goBack(nav.collectionReturnPath)}
              onOpenBook={(s) => nav.navigate(`/books/${encodeURIComponent(s)}`)}
              onOpenSeries={(s) => nav.navigate(`/series/${encodeURIComponent(s)}`)}
              onOpenManage={(s) => nav.navigate(`/collections/${encodeURIComponent(s)}/manage`)}
              onChromeChange={({ canManage, canShare }) => {
                detailCanManage = canManage;
                detailCanShare = canShare;
              }}
              onContentReady={nav.handleAsyncContentReady}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'shelf' && route.tab === 'series'}
          {#key nav.currentNavPos}
            <SeriesScreen
              seriesList={library.seriesList}
              books={library.books}
              loading={!library.booksLoaded}
              authExpired={library.authExpired}
              isAdmin={library.isAdmin}
              navPos={nav.currentNavPos}
              restoreViewState={nav.arrivalKind === 'history'}
              initialQueryString={nav.routeHashQuery}
              onUrlSynced={nav.handleShelfUrlSynced}
              onOpenSeries={(slug) => nav.navigate(`/series/${encodeURIComponent(slug)}`)}
              onOrganizationChanged={library.handleOrganizationChanged}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'shelf' && route.tab === 'authors'}
          {#key nav.currentNavPos}
            <AuthorsScreen
              authorsList={library.authorsList}
              books={library.books}
              loading={!library.booksLoaded}
              authExpired={library.authExpired}
              navPos={nav.currentNavPos}
              restoreViewState={nav.arrivalKind === 'history'}
              initialQueryString={nav.routeHashQuery}
              onUrlSynced={nav.handleShelfUrlSynced}
              onOpenAuthor={(slug) => nav.navigate(`/authors/${encodeURIComponent(slug)}`)}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'shelf' && route.tab === 'collections'}
          {#key nav.currentNavPos}
            <CollectionsScreen
              collectionsList={library.collectionsList}
              books={library.books}
              loading={!library.booksLoaded}
              authExpired={library.authExpired}
              isAdmin={library.isAdmin}
              navPos={nav.currentNavPos}
              restoreViewState={nav.arrivalKind === 'history'}
              initialQueryString={nav.routeHashQuery}
              onUrlSynced={nav.handleShelfUrlSynced}
              onOpenCollection={(slug) => nav.navigate(`/collections/${encodeURIComponent(slug)}`)}
              onOrganizationChanged={library.handleOrganizationChanged}
              onNotify={notify}
            />
          {/key}
        {:else}
          {#key nav.currentNavPos}
            <ShelfScreen
              bind:choosing={shelfChoosing}
              books={library.books}
              seriesList={library.seriesList}
              collectionsList={library.collectionsList}
              authorsList={library.authorsList}
              allTags={library.meta?.all_tags || []}
              jobs={library.jobs}
              activeGutenbergImports={library.activeGutenbergImports}
              loading={!library.booksLoaded}
              authExpired={library.authExpired}
              isAdmin={library.isAdmin}
              discoverEnabled={Boolean(library.meta?.discover_enabled)}
              requestsVersion={library.requestsVersion}
              navPos={nav.currentNavPos}
              restoreViewState={nav.arrivalKind === 'history'}
              initialQueryString={nav.routeHashQuery}
              onUrlSynced={nav.handleShelfUrlSynced}
              onImportGutenberg={library.startGutenbergImport}
              onJobCreated={library.upsertJob}
              onJobsCreated={library.upsertJobs}
              onOrganizationChanged={library.handleOrganizationChanged}
              onOpenBook={(slug) => nav.guardedNavigate(`/books/${encodeURIComponent(slug)}`)}
              onResumeBook={(slug, chapterFile) =>
                nav.navigate(
                  chapterFile
                    ? `/books/${encodeURIComponent(slug)}/listen/${encodeURIComponent(chapterFile)}`
                    : `/books/${encodeURIComponent(slug)}/listen`
                )
              }
              onOpenSeries={(slug) => nav.navigate(`/series/${encodeURIComponent(slug)}`)}
              onOpenCollection={(slug) => nav.navigate(`/collections/${encodeURIComponent(slug)}`)}
              onOpenAuthor={(slug) => nav.navigate(`/authors/${encodeURIComponent(slug)}`)}
              onReconnect={library.handleReconnect}
              onOpenOffline={() => (offlineOpen = true)}
              onOpenAddBook={openAddBook}
              onRequestChanged={library.refreshRequestsCount}
              onNotify={notify}
            />
          {/key}
        {/if}
      </div>
    </main>
  {/if}

  {#if showTabBar}
    <TabBar {activeSection} onNavigate={nav.guardedNavigate} />
  {/if}
  {/if}
</div>

<ConfirmDialog
  bind:open={nav.leavePromptOpen}
  title={LEAVE_GUARD_COPY.title}
  message={LEAVE_GUARD_COPY.message}
  confirmLabel={LEAVE_GUARD_COPY.confirmLabel}
  cancelLabel={LEAVE_GUARD_COPY.cancelLabel}
  tone="danger"
  manageBackLayer={false}
  onconfirm={async () => {
    leaveGuard.prepareConfirmLeave();
    await tick();
  }}
  onafterconfirm={() => leaveGuard.finishConfirmLeave()}
  oncancel={() => leaveGuard.cancelPrompt()}
/>

<ManageSheet
  bind:open={manageOpen}
  isAdmin={library.isAdmin}
  {isDesktop}
  authExpired={library.authExpired}
  authMode={library.authMode}
  sourceUrl={library.meta?.source_url}
  showIdentity={library.showIdentity}
  userName={library.currentUser?.display_name || library.currentUser?.id || ''}
  offlineSupported={offline.supported}
  savedOfflineCount={offline.savedCount}
  isOffline={offline.isOffline}
  {isStandalone}
  discoverEnabled={Boolean(library.meta?.discover_enabled)}
  pendingRequests={library.pendingRequests}
  pendingMatches={library.pendingMatches}
  unresolvedFlags={library.unresolvedFlags}
  activeJobsCount={library.activeJobs.length}
  failedJobsCount={library.failedJobs}
  onOpenAdmin={() => nav.guardedNavigate('/admin')}
  onOpenOffline={() => (offlineOpen = true)}
  onReconnect={library.handleReconnect}
  onOpenSync={() => (syncOpen = true)}
  onInstall={() => {
    if (deferredInstallPrompt) triggerNativeInstall();
    else installOpen = true;
  }}
  onOpenRequests={() => (requestsOpen = true)}
  onOpenAddBook={() => openAddBook()}
  onChooseBooks={enterChooseBooks}
  onOpenAccount={() => (accountOpen = true)}
  onSignOut={handleSignOut}
/>

<AccountDialog
  bind:open={accountOpen}
  userId={library.currentUser?.id || ''}
  userName={library.currentUser?.display_name || library.currentUser?.id || ''}
  onNotify={notify}
/>

{#if library.isAdmin}
  <AddBookDialog
    bind:open={addBookOpen}
    initialFiles={pendingDropFiles}
    onConsumeInitialFiles={() => (pendingDropFiles = null)}
    onJobCreated={library.upsertJob}
    onNotify={notify}
  />
{/if}

<ActivitySheet
  bind:open={jobsOpen}
  jobs={library.jobs}
  books={library.books}
  seriesList={library.seriesList}
  isAdmin={library.isAdmin}
  remoteWorkers={library.remoteWorkers}
  onNavigate={nav.guardedNavigate}
  onJobRemoved={library.handleJobRemoved}
  onJobsCleared={library.handleJobsCleared}
  onQueuedCancelled={library.handleQueuedCancelled}
  onNotify={notify}
/>
<RequestsSheet
  bind:this={requestsRef}
  bind:open={requestsOpen}
  isAdmin={library.isAdmin}
  activeGutenbergImports={library.activeGutenbergImports}
  activeRequestImports={library.activeRequestImports}
  onImportGutenberg={library.startGutenbergImport}
  onJobCreated={library.upsertJob}
  onOpenBook={(slug) => nav.guardedNavigate(`/books/${encodeURIComponent(slug)}`)}
  onNotify={notify}
  onCountChange={(n) => {
    library.pendingRequests = n;
  }}
/>
<OfflineSheet
  bind:open={offlineOpen}
  books={library.books}
  onOpenBook={(slug) => nav.guardedNavigate(`/books/${encodeURIComponent(slug)}`)}
  onSyncNow={() => library.syncPendingOffline(false)}
  onNotify={notify}
/>
<InstallAppDialog
  bind:open={installOpen}
  canNativeInstall={!!deferredInstallPrompt}
  authMode={library.meta?.auth_mode}
  onNativeInstall={triggerNativeInstall}
/>
<EreaderSyncDialog bind:open={syncOpen} onNotify={notify} />

<Toasts items={toasts} hasTabBar={showTabBar && !isAuthSurface} />

<style>
  .qs-shell {
    min-height: 100dvh;
    display: flex;
    flex-direction: column;
  }

  @media (display-mode: standalone) {
    .qs-shell {
      min-height: 100vh;
    }
  }

  .qs-page {
    flex: 1 0 auto;
    width: 100%;
    padding-top: calc(var(--topbar-height) + var(--border-hairline) + var(--safe-top));
    background: var(--color-bg);
  }

  .qs-auth-loading {
    flex: 1 0 auto;
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: center;
    background: var(--color-bg);
  }

  .qs-read-loading {
    margin: var(--space-10) 0;
    color: var(--color-ink-secondary);
    font-size: var(--text-sm);
    text-align: center;
  }

  .qs-container {
    max-width: var(--container-max);
    width: 100%;
    margin: 0 auto;
    padding: 0 calc(var(--space-4) + env(safe-area-inset-right, 0px)) 0
      calc(var(--space-4) + env(safe-area-inset-left, 0px));
  }

  .qs-book-back,
  .qs-book-manage {
    --icon-cutout: var(--color-bg);
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      color var(--duration-press) var(--ease-out),
      background var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }

  .qs-book-back {
    margin-left: calc(var(--space-2) * -1);
    color: var(--color-ink);
  }

  .qs-book-manage {
    margin-right: calc(var(--space-2) * -1);
    color: var(--color-ink-secondary);
  }

  .qs-detail-trailing {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    margin-right: calc(var(--space-2) * -1);
  }

  .qs-detail-trailing .qs-book-manage {
    margin-right: 0;
  }

  .qs-book-back:active,
  .qs-book-manage:active {
    --icon-cutout: var(--color-surface-subtle);
    background: var(--color-surface-subtle);
    color: var(--color-ink);
    transform: scale(var(--press-scale));
  }

  .qs-book-back:focus-visible,
  .qs-book-manage:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .qs-book-manage-icon {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .qs-book-attention-dot {
    position: absolute;
    top: calc(var(--space-1) * -1);
    right: calc(var(--space-1) * -1);
    width: var(--space-2);
    height: var(--space-2);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
    border: var(--border-indicator) solid var(--color-bg);
  }

  @media (hover: hover) and (pointer: fine) {
    .qs-book-back:hover,
    .qs-book-manage:hover {
      --icon-cutout: var(--color-surface-subtle);
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .qs-book-back,
    .qs-book-manage {
      transition-duration: 0.01ms;
    }

    .qs-book-back:active,
    .qs-book-manage:active {
      transform: none;
    }
  }

  @media (min-width: 640px) {
    .qs-container {
      padding: 0 calc(var(--space-6) + env(safe-area-inset-right, 0px)) 0
        calc(var(--space-6) + env(safe-area-inset-left, 0px));
    }
  }

  @media (min-width: 960px) {
    .qs-container {
      padding: 0 calc(var(--space-8) + env(safe-area-inset-right, 0px)) 0
        calc(var(--space-8) + env(safe-area-inset-left, 0px));
    }
  }
</style>
