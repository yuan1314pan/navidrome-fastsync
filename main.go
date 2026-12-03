package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

type Config struct {
	ListenAddr      string
	UpstreamURL     string
	DBPath          string
	RefreshInterval time.Duration
	AuthCacheTTL    time.Duration
}

func loadConfig() Config {
	return Config{
		ListenAddr:      envOr("LISTEN_ADDR", ":4534"),
		UpstreamURL:     strings.TrimRight(envOr("UPSTREAM_URL", "http://127.0.0.1:4533"), "/"),
		DBPath:          envOr("NAVIDROME_DB_PATH", "/data/navidrome.db"),
		RefreshInterval: time.Duration(envInt("REFRESH_SECONDS", 60)) * time.Second,
		AuthCacheTTL:    time.Duration(envInt("AUTH_CACHE_SECONDS", 300)) * time.Second,
	}
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil && v > 0 {
		return v
	}
	return def
}

type SubsonicSong struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	Artist       string  `json:"artist"`
	ArtistID     string  `json:"artistId,omitempty"`
	Album        string  `json:"album"`
	AlbumID      string  `json:"albumId,omitempty"`
	AlbumArtist  string  `json:"albumArtist,omitempty"`
	Path         string  `json:"path"`
	Duration     float64 `json:"duration"`
	Size         int64   `json:"size"`
	Suffix       string  `json:"suffix"`
	BitRate      int     `json:"bitRate,omitempty"`
	SamplingRate int     `json:"samplingRate,omitempty"`
	ChannelCount int     `json:"channelCount,omitempty"`
	Track        int     `json:"track,omitempty"`
	DiscNumber   int     `json:"discNumber,omitempty"`
	Year         int     `json:"year,omitempty"`
	Genre        string  `json:"genre,omitempty"`
	CoverArt     string  `json:"coverArt,omitempty"`
	Created      string  `json:"created,omitempty"`
	PlayCount    int     `json:"playCount,omitempty"`
	Played       string  `json:"played,omitempty"`
	Starred      string  `json:"starred,omitempty"`
	UserRating   int     `json:"userRating,omitempty"`
}

type UserAnnotation struct {
	Starred   string
	Rating    int
	PlayCount int
	Played    string
}

type PrebuiltPage struct {
	Raw  []byte
	Gzip []byte
}

type Snapshot struct {
	Version     string
	Total       int
	Songs       []SubsonicSong
	Pages500    []PrebuiltPage
	Annotations map[string]map[string]UserAnnotation
	BuiltAt     time.Time
}

type authEntry struct {
	ok      bool
	expires time.Time
}

type AuthVerifier struct {
	upstream string
	ttl      time.Duration
	client   *http.Client
	mu       sync.RWMutex
	cache    map[string]authEntry
}

func NewAuthVerifier(upstream string, ttl time.Duration) *AuthVerifier {
	return &AuthVerifier{
		upstream: upstream,
		ttl:      ttl,
		client:   &http.Client{Timeout: 5 * time.Second},
		cache:    make(map[string]authEntry),
	}
}

func (a *AuthVerifier) Verify(ctx context.Context, q url.Values) (string, bool) {
	user := q.Get("u")
	if user == "" {
		return "", false
	}
	keyRaw := user + "|" + q.Get("t") + "|" + q.Get("s") + "|" + q.Get("p")
	sum := sha256.Sum256([]byte(keyRaw))
	key := hex.EncodeToString(sum[:])

	now := time.Now()
	a.mu.RLock()
	if e, ok := a.cache[key]; ok && now.Before(e.expires) {
		a.mu.RUnlock()
		return user, e.ok
	}
	a.mu.RUnlock()

	pingQ := url.Values{}
	for _, k := range []string{"u", "t", "s", "p", "v", "c"} {
		if v := q.Get(k); v != "" {
			pingQ.Set(k, v)
		}
	}
	if pingQ.Get("v") == "" {
		pingQ.Set("v", "1.16.1")
	}
	if pingQ.Get("c") == "" {
		pingQ.Set("c", "FastSync")
	}
	pingQ.Set("f", "json")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.upstream+"/rest/ping.view?"+pingQ.Encode(), nil)
	if err != nil {
		return user, false
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return user, false
	}
	defer resp.Body.Close()

	var body struct {
		SubsonicResponse struct {
			Status string `json:"status"`
		} `json:"subsonic-response"`
	}
	ok := resp.StatusCode == http.StatusOK &&
		json.NewDecoder(resp.Body).Decode(&body) == nil &&
		body.SubsonicResponse.Status == "ok"

	a.mu.Lock()
	a.cache[key] = authEntry{ok: ok, expires: now.Add(a.ttl)}
	a.mu.Unlock()
	return user, ok
}

type SnapshotStore struct {
	dbPath  string
	current atomic.Pointer[Snapshot]
}

func NewSnapshotStore(dbPath string) *SnapshotStore {
	return &SnapshotStore{dbPath: dbPath}
}

func (s *SnapshotStore) openRO() (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(3000)", s.dbPath)
	return sql.Open("sqlite", dsn)
}

func (s *SnapshotStore) probeVersion(db *sql.DB) (string, error) {
	var songCnt int64
	var maxSongUpd sql.NullString
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(updated_at), '') FROM media_file WHERE COALESCE(missing, 0) = 0`).Scan(&songCnt, &maxSongUpd); err != nil {
		return "", err
	}
	var annCnt int64
	var maxStarred sql.NullString
	_ = db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(starred_at), '') FROM annotation WHERE item_type = 'media_file'`).Scan(&annCnt, &maxStarred)
	return fmt.Sprintf("%d|%s|%d|%s", songCnt, maxSongUpd.String, annCnt, maxStarred.String), nil
}

func (s *SnapshotStore) RefreshIfNeeded() error {
	db, err := s.openRO()
	if err != nil {
		return err
	}
	defer db.Close()

	ver, err := s.probeVersion(db)
	if err != nil {
		return err
	}
	if cur := s.current.Load(); cur != nil && cur.Version == ver {
		return nil
	}

	started := time.Now()
	rows, err := db.Query(`
		SELECT
			id,
			COALESCE(title, ''),
			COALESCE(artist, ''),
			COALESCE(artist_id, ''),
			COALESCE(album, ''),
			COALESCE(album_id, ''),
			COALESCE(album_artist, ''),
			COALESCE(path, ''),
			COALESCE(duration, 0),
			COALESCE(size, 0),
			COALESCE(suffix, ''),
			COALESCE(bit_rate, 0),
			COALESCE(sample_rate, 0),
			COALESCE(channels, 0),
			COALESCE(track_number, 0),
			COALESCE(disc_number, 0),
			COALESCE(year, 0),
			COALESCE(genre, ''),
			COALESCE(has_cover_art, 0),
			COALESCE(created_at, '')
		FROM media_file
		WHERE COALESCE(missing, 0) = 0
		ORDER BY id ASC
	`)
	if err != nil {
		return fmt.Errorf("query media_file: %w", err)
	}
	defer rows.Close()

	songs := make([]SubsonicSong, 0, 10000)
	for rows.Next() {
		var item SubsonicSong
		var hasCover int
		if err := rows.Scan(
			&item.ID, &item.Title, &item.Artist, &item.ArtistID,
			&item.Album, &item.AlbumID, &item.AlbumArtist, &item.Path,
			&item.Duration, &item.Size, &item.Suffix,
			&item.BitRate, &item.SamplingRate, &item.ChannelCount,
			&item.Track, &item.DiscNumber, &item.Year, &item.Genre,
			&hasCover, &item.Created,
		); err != nil {
			return err
		}
		if hasCover != 0 {
			item.CoverArt = "mf-" + item.ID
		}
		songs = append(songs, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	annotations := make(map[string]map[string]UserAnnotation)
	annRows, err := db.Query(`
		SELECT u.user_name, a.item_id, COALESCE(a.starred, 0), COALESCE(a.starred_at, ''),
		       COALESCE(a.rating, 0), COALESCE(a.play_count, 0), COALESCE(a.play_date, '')
		FROM annotation a
		JOIN user u ON u.id = a.user_id
		WHERE a.item_type = 'media_file'
		  AND (COALESCE(a.starred, 0) = 1 OR COALESCE(a.rating, 0) > 0 OR COALESCE(a.play_count, 0) > 0)
	`)
	if err == nil {
		defer annRows.Close()
		for annRows.Next() {
			var uname, songID, starredAt, playDate string
			var starred, rating, playCount int
			if err := annRows.Scan(&uname, &songID, &starred, &starredAt, &rating, &playCount, &playDate); err == nil {
				m, exists := annotations[uname]
				if !exists {
					m = make(map[string]UserAnnotation)
					annotations[uname] = m
				}
				var st string
				if starred != 0 {
					if starredAt != "" {
						st = starredAt
					} else {
						st = time.Now().UTC().Format(time.RFC3339)
					}
				}
				m[songID] = UserAnnotation{
					Starred:   st,
					Rating:    rating,
					PlayCount: playCount,
					Played:    playDate,
				}
			}
		}
	}

	const pageSize = 500
	pages := make([]PrebuiltPage, 0, (len(songs)+pageSize-1)/pageSize)
	for start := 0; start < len(songs); start += pageSize {
		end := start + pageSize
		if end > len(songs) {
			end = len(songs)
		}
		raw, gz := encodeSearch3Page(songs[start:end])
		pages = append(pages, PrebuiltPage{Raw: raw, Gzip: gz})
	}

	snap := &Snapshot{
		Version:     ver,
		Total:       len(songs),
		Songs:       songs,
		Pages500:    pages,
		Annotations: annotations,
		BuiltAt:     time.Now(),
	}
	s.current.Store(snap)
	log.Printf("[FastSync] 快照已刷新: songs=%d pages=%d users=%d cost=%s",
		snap.Total, len(snap.Pages500), len(snap.Annotations), time.Since(started).Round(time.Millisecond))
	return nil
}

func encodeSearch3Page(songs []SubsonicSong) ([]byte, []byte) {
	if songs == nil {
		songs = []SubsonicSong{}
	}
	payload := map[string]any{
		"subsonic-response": map[string]any{
			"status":        "ok",
			"version":       "1.16.1",
			"type":          "navidrome",
			"serverVersion": "fast-sync-gateway",
			"openSubsonic":  true,
			"searchResult3": map[string]any{
				"song": songs,
			},
		},
	}
	raw, _ := json.Marshal(payload)
	var buf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	_, _ = gw.Write(raw)
	_ = gw.Close()
	return raw, buf.Bytes()
}

func writeSubsonicError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"subsonic-response": map[string]any{
			"status":  "failed",
			"version": "1.16.1",
			"error": map[string]any{
				"code":    code,
				"message": msg,
			},
		},
	})
}

func main() {
	cfg := loadConfig()
	upstreamURL, err := url.Parse(cfg.UpstreamURL)
	if err != nil {
		log.Fatalf("无效 UPSTREAM_URL: %v", err)
	}

	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)
	store := NewSnapshotStore(cfg.DBPath)
	auth := NewAuthVerifier(cfg.UpstreamURL, cfg.AuthCacheTTL)

	if err := store.RefreshIfNeeded(); err != nil {
		log.Printf("[FastSync] 初始快照加载失败（将回退上游并重试）: %v", err)
	}
	go func() {
		ticker := time.NewTicker(cfg.RefreshInterval)
		defer ticker.Stop()
		for range ticker.C {
			if err := store.RefreshIfNeeded(); err != nil {
				log.Printf("[FastSync] 快照刷新失败: %v", err)
			}
		}
	}()

	emptyRaw, emptyGz := encodeSearch3Page(nil)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			snap := store.current.Load()
			total := 0
			if snap != nil {
				total = snap.Total
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = fmt.Fprintf(w, `{"status":"ok","songs":%d}`, total)
			return
		}

		q := r.URL.Query()
		isFastSearch3 := strings.HasSuffix(r.URL.Path, "/rest/search3.view") &&
			q.Get("query") == "" &&
			q.Get("f") == "json" &&
			(q.Get("artistCount") == "" || q.Get("artistCount") == "0") &&
			(q.Get("albumCount") == "" || q.Get("albumCount") == "0")

		if !isFastSearch3 {
			proxy.ServeHTTP(w, r)
			return
		}

		snap := store.current.Load()
		if snap == nil {
			proxy.ServeHTTP(w, r)
			return
		}

		user, ok := auth.Verify(r.Context(), q)
		if !ok {
			writeSubsonicError(w, 40, "Wrong username or password")
			return
		}

		songCount := 20
		if v, err := strconv.Atoi(q.Get("songCount")); err == nil && v >= 0 {
			songCount = v
		}
		if songCount > 5000 {
			songCount = 5000
		}
		songOffset := 0
		if v, err := strconv.Atoi(q.Get("songOffset")); err == nil && v >= 0 {
			songOffset = v
		}

		acceptGzip := strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-FastSync-Cache", "HIT")

		if songCount == 0 || songOffset >= snap.Total {
			if acceptGzip {
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(emptyGz)
			} else {
				_, _ = w.Write(emptyRaw)
			}
			return
		}

		userAnn := snap.Annotations[user]
		if len(userAnn) == 0 && songCount == 500 && songOffset%500 == 0 {
			page := snap.Pages500[songOffset/500]
			if acceptGzip {
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(page.Gzip)
			} else {
				_, _ = w.Write(page.Raw)
			}
			return
		}

		end := songOffset + songCount
		if end > snap.Total {
			end = snap.Total
		}
		slice := make([]SubsonicSong, end-songOffset)
		copy(slice, snap.Songs[songOffset:end])
		if len(userAnn) > 0 {
			for i := range slice {
				if ann, ok := userAnn[slice[i].ID]; ok {
					slice[i].Starred = ann.Starred
					slice[i].UserRating = ann.Rating
					slice[i].PlayCount = ann.PlayCount
					slice[i].Played = ann.Played
				}
			}
		}

		raw, gz := encodeSearch3Page(slice)
		if acceptGzip {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gz)
		} else {
			_, _ = w.Write(raw)
		}
	})

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("[FastSync] 监听 %s → 上游 %s (DB: %s)", cfg.ListenAddr, cfg.UpstreamURL, cfg.DBPath)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
