import UIKit

/// A list on the user's own page, which the core serves as the feed channel `me:<id>`.
struct MineList: Hashable, Sendable {
    let id: String
    let title: String

    var channelId: String { "me:\(id)" }

    /// The lists of `mode`'s own page; none on a platform without one.
    static func lists(of mode: ModeID) -> [MineList] {
        switch mode {
        case .douyin, .tiktok:
            let works = [MineList(id: "posts", title: "作品"), MineList(id: "likes", title: "喜欢"), MineList(id: "collect", title: "收藏")]
            // What Douyin recorded as watched, and the lives watched on this device (#1986).
            return mode == .douyin ? works + [MineList(id: "history", title: "观看历史")] : works
        default:
            return []
        }
    }
}

/// 我的, of the platform being browsed (#2009): the user's own page and lists where the core has one, and elsewhere
/// the login, the platform's channels of the user's own and what was watched on it.
@MainActor
final class MineViewController: UIViewController {
    /// The platforms with a whole page of the user's own, offered whichever is browsed.
    private static let pageModes: [ModeID] = [.douyin, .tiktok]

    private enum Section: Equatable {
        case header
        case channels([ChannelTab])
        case lists([MineList])
        case cards([MediaCard])
        case heading(String)
        case note(String)
    }

    private struct ListState {
        var items: [MediaCard] = []
        var cursor = ""
        var hasMore = true
        var loading = false
        var error: String?
    }

    private let store: AppStore
    private let router: AppRouting

    private(set) var mode: ModeID
    private var list: MineList?
    private var profiles: [ModeID: CoreMyProfile] = [:]
    private var profileError: String?
    private var state = ListState()
    /// Counts the lists asked for, so that an answer to the one before is dropped.
    private var generation = 0
    private var sections: [Section] = []

    private let modePicker = UISegmentedControl()
    private var collectionView: UICollectionView!

    init(store: AppStore, router: AppRouting) {
        self.store = store
        self.router = router
        self.mode = store.activeMode
        super.init(nibName: nil, bundle: nil)
        list = MineList.lists(of: mode).first
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    /// Shows the platform being browsed, whichever was looked at here last.
    func followActiveMode() {
        show(store.activeMode)
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = Theme.canvas
        navigationItem.title = "我的"
        navigationItem.largeTitleDisplayMode = .never
        setupViews()
        rebuildModePicker()
        rebuild()
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(libraryChanged), name: .myDouyinLibraryDidChange, object: store)
        center.addObserver(self, selector: #selector(accountsChanged), name: .myDouyinAuthDidChange, object: store)
        center.addObserver(self, selector: #selector(settingsChanged), name: .myDouyinSettingsDidChange, object: store)
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        reload(blank: false)
    }

    // MARK: - What is shown

    private var signedIn: Bool { store.modeStatuses[mode]?.signedIn == true }

    private var modes: [ModeID] {
        [store.activeMode] + Self.pageModes.filter { $0 != store.activeMode && !store.settings.hiddenModes.contains($0) }
    }

    private func show(_ next: ModeID) {
        guard next != mode else { return rebuildModePicker() }
        mode = next
        list = MineList.lists(of: next).first
        guard isViewLoaded else { return }
        rebuildModePicker()
        if view.window != nil { reload(blank: true) } else { clearList(); rebuild() }
    }

    private func rebuildModePicker() {
        guard isViewLoaded else { return }
        let modes = modes
        modePicker.removeAllSegments()
        for (i, mode) in modes.enumerated() {
            modePicker.insertSegment(withTitle: mode.shortLabel, at: i, animated: false)
        }
        modePicker.selectedSegmentIndex = modes.firstIndex(of: mode) ?? 0
    }

    private func clearList() {
        generation += 1
        state = ListState()
        profileError = nil
    }

    /// Reads the page again; `blank` drops what is shown first, as it is another list's.
    private func reload(blank: Bool) {
        if blank { clearList() }
        if list == nil {
            loadPlatform()
        } else if signedIn {
            loadProfile()
            loadList(from: "")
        }
        rebuild()
    }

    private func loadPlatform() {
        Task { [weak self, store, mode] in
            if store.channels(for: mode).isEmpty { _ = try? await store.loadChannels(for: mode) }
            self?.rebuild()
            await store.refreshHistory()
            self?.collectionView.refreshControl?.endRefreshing()
        }
    }

    private func loadProfile() {
        Task { [weak self, store, mode] in
            do {
                let profile = try await store.client().me(mode: mode)
                self?.profiles[mode] = profile
                self?.profileError = nil
            } catch {
                guard self?.mode == mode else { return }
                self?.profileError = PlaybackEngine.message(for: error)
            }
            self?.rebuild()
        }
    }

    private func loadList(from cursor: String) {
        guard let list, cursor.isEmpty || !state.loading else { return }
        if cursor.isEmpty { generation += 1 }
        state.loading = true
        state.error = nil
        Task { [weak self, store, mode, generation] in
            let result: Result<PagedFeedResult, any Error>
            do {
                result = .success(try await store.media().feed(mode: mode, channelId: list.channelId, cursor: cursor, filter: [:]))
            } catch {
                result = .failure(error)
            }
            guard let self, self.generation == generation else { return }
            self.state.loading = false
            switch result {
            case .success(let page):
                var seen = Set(cursor.isEmpty ? [] : self.state.items.map(\.id))
                let fresh = page.snapshot.gridItems.filter { seen.insert($0.id).inserted }
                self.state.items = cursor.isEmpty ? fresh : self.state.items + fresh
                self.state.cursor = page.nextCursor
                self.state.hasMore = page.hasMore && !page.nextCursor.isEmpty
            case .failure(let error):
                self.state.error = PlaybackEngine.message(for: error)
            }
            self.collectionView.refreshControl?.endRefreshing()
            self.rebuild()
        }
    }

    private func rebuild() {
        guard isViewLoaded else { return }
        var built: [Section] = [.header]
        if list == nil {
            let own = Self.personalChannels(of: mode, in: store.channels(for: mode))
            if !own.isEmpty { built.append(.channels(own)) }
            built.append(.heading("观看历史"))
            let watched = store.watchHistory.filter { $0.source == mode }
            built.append(watched.isEmpty ? .note("还没有这个平台的观看记录") : .cards(watched))
        } else if signedIn {
            built.append(.lists(MineList.lists(of: mode)))
            if !state.items.isEmpty { built.append(.cards(state.items)) }
            if let error = state.error {
                built.append(.note(error))
            } else if state.items.isEmpty {
                built.append(.note(state.loading ? "加载中…" : "这里还没有内容"))
            }
        }
        sections = built
        collectionView.reloadData()
    }

    /// Those of a platform's tabs that hold what is the viewer's own: 收藏, 追剧, 书架, 订阅, 关注, 片源.
    static func personalChannels(of mode: ModeID, in tabs: [ChannelTab]) -> [ChannelTab] {
        let own: Set<String> = ["mine", "subs", "shelf", "recent", "track", "history", "follow", "following", "favorites"]
        return tabs.filter { own.contains($0.id) || ($0.kind == .sources && $0.id == "sources") || (mode == .youtube && $0.id == "library") || (mode == .live && $0.id == "live") }
    }

    // MARK: - Actions

    @objc private func pickMode() {
        let modes = modes
        guard modes.indices.contains(modePicker.selectedSegmentIndex) else { return }
        show(modes[modePicker.selectedSegmentIndex])
    }

    private func pick(_ next: MineList) {
        guard next != list else { return }
        list = next
        clearList()
        loadList(from: "")
        rebuild()
    }

    @objc private func pulled() {
        reload(blank: false)
        if list != nil, !signedIn { collectionView.refreshControl?.endRefreshing() }
    }

    @objc private func libraryChanged() {
        if list == nil { rebuild() }
    }

    @objc private func accountsChanged() {
        profiles.removeAll()
        if view.window != nil { reload(blank: true) } else { clearList(); rebuild() }
    }

    @objc private func settingsChanged() {
        rebuildModePicker()
        rebuild()
    }

    private func openAccount() {
        router.openAccounts(highlighting: mode, from: self)
    }

    /// 获赞 is a total with no list behind it; 关注 and 粉丝 list the accounts.
    private func openStat(_ title: String) {
        guard let profile = profiles[mode] else { return }
        if title == "获赞" {
            let alert = UIAlertController(title: "「\(profile.name)」共获得 \(MineHeaderCell.short(profile.likes)) 个赞", message: nil, preferredStyle: .alert)
            alert.addAction(UIAlertAction(title: "知道了", style: .default))
            return present(alert, animated: true)
        }
        let list = MineList(id: title == "关注" ? "following" : "followers", title: title)
        let page = MinePeopleViewController(mode: mode, list: list, store: store, router: router)
        page.hidesBottomBarWhenPushed = true
        navigationController?.pushViewController(page, animated: true)
    }

    private func open(_ channel: ChannelTab) {
        store.selectChannel(channel.id, for: mode)
        router.switchToTab(.discover)
    }

    // MARK: - Views

    private func setupViews() {
        modePicker.addTarget(self, action: #selector(pickMode), for: .valueChanged)
        let layout = UICollectionViewCompositionalLayout { [weak self] index, environment in
            guard let self, self.sections.indices.contains(index) else { return Self.rows(top: 0) }
            return self.layout(of: self.sections[index], width: environment.container.effectiveContentSize.width)
        }
        collectionView = UICollectionView(frame: .zero, collectionViewLayout: layout)
        collectionView.backgroundColor = Theme.canvas
        collectionView.alwaysBounceVertical = true
        collectionView.dataSource = self
        collectionView.delegate = self
        let refresh = UIRefreshControl()
        refresh.addTarget(self, action: #selector(pulled), for: .valueChanged)
        collectionView.refreshControl = refresh
        for cell in [MineHeaderCell.self, MineRowCell.self, MineSegmentCell.self, MineHeadingCell.self, MineNoteCell.self, ShortVideoCardCell.self,
                     DramaPosterCardCell.self, LandscapeVideoCardCell.self, BookListRowCell.self, AudioRowCell.self] as [UICollectionViewCell.Type] {
            collectionView.register(cell, forCellWithReuseIdentifier: String(describing: cell))
        }
        for subview in [modePicker, collectionView!] {
            subview.translatesAutoresizingMaskIntoConstraints = false
            view.addSubview(subview)
        }
        NSLayoutConstraint.activate([
            modePicker.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor, constant: Theme.Space.sm),
            modePicker.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: Theme.Space.lg),
            modePicker.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -Theme.Space.lg),
            collectionView.topAnchor.constraint(equalTo: modePicker.bottomAnchor, constant: Theme.Space.sm),
            collectionView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            collectionView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            collectionView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
    }

    private enum CardStyle { case short, poster, landscape, book, audio }

    private var cardStyle: CardStyle {
        if mode.isReaderMode { return .book }
        if mode.isAudioMode { return .audio }
        if mode.isComicMode { return .poster }
        switch mode.content {
        case .shortVideo: return .short
        case .drama: return .poster
        default: return .landscape
        }
    }

    private static func rows(top: CGFloat, height: CGFloat = 52, spacing: CGFloat = 0) -> NSCollectionLayoutSection {
        let size = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1), heightDimension: .estimated(height))
        let section = NSCollectionLayoutSection(group: .vertical(layoutSize: size, subitems: [NSCollectionLayoutItem(layoutSize: size)]))
        section.interGroupSpacing = spacing
        section.contentInsets = NSDirectionalEdgeInsets(top: top, leading: Theme.Space.lg, bottom: Theme.Space.sm, trailing: Theme.Space.lg)
        return section
    }

    private func layout(of section: Section, width: CGFloat) -> NSCollectionLayoutSection {
        guard case .cards = section else { return Self.rows(top: Theme.Space.xs, height: section == .header ? 140 : 52) }
        let columns: Int
        let height: CGFloat
        switch cardStyle {
        case .short, .poster: (columns, height) = (width >= 960 ? 5 : width >= 600 ? 4 : 3, 216)
        case .landscape: (columns, height) = (width >= 960 ? 3 : 2, 180)
        case .book, .audio: return Self.rows(top: Theme.Space.sm, height: 110, spacing: 10)
        }
        let item = NSCollectionLayoutItem(layoutSize: NSCollectionLayoutSize(widthDimension: .fractionalWidth(1 / CGFloat(columns)), heightDimension: .estimated(height)))
        let size = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1), heightDimension: .estimated(height))
        let group = NSCollectionLayoutGroup.horizontalCompat(layoutSize: size, repeatingSubitem: item, count: columns)
        group.interItemSpacing = .fixed(10)
        let grid = NSCollectionLayoutSection(group: group)
        grid.interGroupSpacing = Theme.Space.lg
        grid.contentInsets = NSDirectionalEdgeInsets(top: Theme.Space.sm, leading: Theme.Space.lg, bottom: Theme.Space.xl, trailing: Theme.Space.lg)
        return grid
    }

    private func configure(_ header: MineHeaderCell) {
        let status = store.modeStatuses[mode]
        let account = mode.supportsAccount ? (signedIn ? "账号管理" : "登录") : nil
        guard list != nil, signedIn else {
            let name = status?.accountName ?? ""
            let note = signedIn ? "已登录" : mode.supportsAccount ? "未登录，登录后同步这个平台的收藏和记录" : "这个平台不需要登录"
            header.configure(name: name.isEmpty ? mode.label : name, detail: note, bio: "", icon: mode, avatar: nil, accent: Theme.accent(for: mode), account: account)
            header.onAccount = { [weak self] in self?.openAccount() }
            return
        }
        let profile = profiles[mode]
        var detail = profileError ?? "加载中…"
        if let profile {
            detail = (mode == .douyin ? "抖音号：" : "@") + profile.handle
            if !profile.place.isEmpty { detail += " · IP：\(profile.place)" }
        }
        header.configure(
            name: profile?.name ?? status?.accountName ?? mode.label, detail: detail, bio: profile?.signature ?? "", icon: nil,
            avatar: profile.flatMap { URL(string: $0.avatar) }, accent: Theme.accent(for: mode), account: account,
            stats: profile.map { [($0.likes, "获赞"), ($0.following, "关注"), ($0.followers, "粉丝")] } ?? []
        )
        header.onStat = { [weak self] in self?.openStat($0) }
        header.onAccount = { [weak self] in self?.openAccount() }
    }
}

extension MineViewController: UICollectionViewDataSource, UICollectionViewDelegate {
    func numberOfSections(in collectionView: UICollectionView) -> Int { sections.count }

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int {
        switch sections[section] {
        case .channels(let tabs): return tabs.count
        case .cards(let cards): return cards.count
        case .header, .lists, .heading, .note: return 1
        }
    }

    private func dequeue<Cell: UICollectionViewCell>(_ type: Cell.Type, at indexPath: IndexPath) -> Cell {
        collectionView.dequeueReusableCell(withReuseIdentifier: String(describing: type), for: indexPath) as! Cell
    }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        switch sections[indexPath.section] {
        case .header:
            let cell = dequeue(MineHeaderCell.self, at: indexPath)
            configure(cell)
            return cell
        case .channels(let tabs):
            let cell = dequeue(MineRowCell.self, at: indexPath)
            let title = tabs[indexPath.item].title
            cell.configure(title: title == "我的" ? "收藏与记录" : title) // as B 站 calls it, on a page of that name
            return cell
        case .lists(let lists):
            let cell = dequeue(MineSegmentCell.self, at: indexPath)
            cell.configure(titles: lists.map(\.title), selected: lists.firstIndex { $0 == list } ?? 0) { [weak self] in self?.pick(lists[$0]) }
            return cell
        case .heading(let text):
            let cell = dequeue(MineHeadingCell.self, at: indexPath)
            cell.label.text = text
            return cell
        case .note(let text):
            let cell = dequeue(MineNoteCell.self, at: indexPath)
            cell.label.text = text
            return cell
        case .cards(let cards):
            let card = cards[indexPath.item]
            switch cardStyle {
            case .short:
                let cell = dequeue(ShortVideoCardCell.self, at: indexPath)
                cell.configure(with: card)
                return cell
            case .poster:
                let cell = dequeue(DramaPosterCardCell.self, at: indexPath)
                cell.configure(with: card, aspectOverride: card.source == .hongguo ? .portrait : .poster)
                return cell
            case .landscape:
                let cell = dequeue(LandscapeVideoCardCell.self, at: indexPath)
                cell.configure(with: card)
                return cell
            case .book:
                let cell = dequeue(BookListRowCell.self, at: indexPath)
                cell.configure(with: card)
                return cell
            case .audio:
                let cell = dequeue(AudioRowCell.self, at: indexPath)
                cell.configure(with: card)
                return cell
            }
        }
    }

    func collectionView(_ collectionView: UICollectionView, willDisplay cell: UICollectionViewCell, forItemAt indexPath: IndexPath) {
        guard list != nil, case .cards(let cards) = sections[indexPath.section], indexPath.item >= cards.count - 6, state.hasMore, state.error == nil else { return }
        loadList(from: state.cursor)
    }

    func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        switch sections[indexPath.section] {
        case .channels(let tabs): open(tabs[indexPath.item])
        case .cards(let cards): router.openCard(cards[indexPath.item], playlist: cards, from: self)
        case .note: reload(blank: false)
        case .header, .lists, .heading: break
        }
    }
}
