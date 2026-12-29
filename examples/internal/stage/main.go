package stage

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	//go:embed page.html
	page string
	//go:embed stage.html
	stageHTML string
)

// Main is the whole program: the pages, or with --auto the stories in a terminal.
func Main(name string, scenes ...Scene) {
	listen := flag.String("listen", "127.0.0.1:8090", "address of the page")
	arned := flag.String("arned", "arned", "path of the arned binary")
	auto := flag.Bool("auto", false, "play the stories in the terminal and exit")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [flags] [scene...]\n\nScenes (all if none is named):\n", name)
		for _, s := range scenes {
			fmt.Fprintf(os.Stderr, "  %-10s %s\n", s.ID, s.Title)
		}
		fmt.Fprintln(os.Stderr, "\nFlags:")
		flag.PrintDefaults()
	}
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	chosen, err := choose(scenes, flag.Args())
	if err == nil {
		err = Run(ctx, *listen, *arned, *auto, chosen...)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, name+":", err)
		os.Exit(1)
	}
}

func choose(scenes []Scene, ids []string) ([]Scene, error) {
	if len(ids) == 0 {
		return scenes, nil
	}
	var chosen []Scene
	for _, id := range ids {
		i := slices.IndexFunc(scenes, func(s Scene) bool { return s.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("there is no scene %q; --help lists them", id)
		}
		chosen = append(chosen, scenes[i])
	}
	return chosen, nil
}

// Run serves the scenes until ctx ends, or plays their stories if auto is set.
func Run(ctx context.Context, listen, arned string, auto bool, scenes ...Scene) error {
	// Listen before any node starts, so no webhook is missed.
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	address := listener.Addr().String()
	house := &house{ctx: ctx, arned: arned, address: address, scenes: map[string]*slot{}}
	for _, scene := range scenes {
		house.scenes[scene.ID] = &slot{scene: scene}
	}
	defer house.close()
	server := &http.Server{Handler: house.routes(scenes), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	if !auto {
		fmt.Printf("Ready: open http://%s\nPress Ctrl+C to stop. Everything is forgotten then.\n", address)
		<-ctx.Done()
		return nil
	}
	for _, scene := range scenes {
		if err := house.tell(ctx, scene); err != nil {
			return fmt.Errorf("%s: %w", scene.ID, err)
		}
	}
	return nil
}

// house holds the scenes. Each starts when its page is first opened.
type house struct {
	ctx            context.Context
	arned, address string
	scenes         map[string]*slot
}

type slot struct {
	scene Scene
	stage atomic.Pointer[Stage] // nil unless the scene is running
	mu    sync.Mutex            // held while it starts or stops
	stop  func()
}

func (h *house) open(s *slot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stage.Load() != nil {
		return nil
	}
	if h.ctx.Err() != nil {
		return errors.New("the program is stopping")
	}
	stage, stop, err := open(h.ctx, s.scene, h.arned, "http://"+h.address+"/"+s.scene.ID+"/hook")
	if err == nil {
		s.stop = stop
		s.stage.Store(stage)
	}
	return err
}

func (s *slot) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stage.Swap(nil) != nil {
		s.stop()
	}
}

func (h *house) close() {
	for _, s := range h.scenes {
		s.end()
	}
}

// tell plays one story in the terminal.
func (h *house) tell(ctx context.Context, scene Scene) error {
	fmt.Printf("\n== %s ==\nStarting a new network...\n", scene.Title)
	s := h.scenes[scene.ID]
	if err := h.open(s); err != nil {
		return err
	}
	defer s.end()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	stage := s.stage.Load()
	err := stage.play.Story(ctx)
	stage.mu.Lock()
	defer stage.mu.Unlock()
	for _, e := range stage.log {
		fmt.Printf("\n%s: %s\n  %s\n", e.Who, e.Title, e.Text)
	}
	if err == nil {
		fmt.Println("\nEvery step ended as it should.")
	}
	return err
}

func (h *house) routes(scenes []Scene) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if len(scenes) == 1 {
			http.Redirect(w, r, "/"+scenes[0].ID+"/", http.StatusFound)
			return
		}
		var list strings.Builder
		for _, s := range scenes {
			fmt.Fprintf(&list, `<li class="panel"><h2><a href="/%s/">%s</a></h2><p>%s</p></li>`,
				s.ID, html.EscapeString(s.Title), html.EscapeString(s.Summary))
		}
		send(w, "See it run", "Pick a situation and play every person in it. The people and the money are made up. The network is real: each story starts its own node on your computer, and every payment is a signed transaction.",
			`<ul class="menu">`+list.String()+`</ul>`)
	})
	for _, scene := range scenes {
		s := h.scenes[scene.ID]
		mux.HandleFunc("GET /"+scene.ID+"/{$}", func(w http.ResponseWriter, _ *http.Request) {
			send(w, scene.Title, scene.Summary, frame(scene.Page, len(scenes) > 1))
		})
		Action(mux, scene.ID+"/start", func(context.Context, struct{}) (any, error) { return nil, h.open(s) })
		// Starting again throws the network away. The page then starts a new one.
		Action(mux, scene.ID+"/stop", func(context.Context, struct{}) (any, error) { s.end(); return nil, nil })
		mux.HandleFunc("/"+scene.ID+"/", func(w http.ResponseWriter, r *http.Request) {
			stage := s.stage.Load()
			if stage == nil {
				// The node also calls while the scene is being set up. Nobody waits for that.
				reply(w, nil, errors.New("this story is not running: reload the page to start it"))
				return
			}
			http.StripPrefix("/"+scene.ID, stage.pages).ServeHTTP(w, r)
		})
	}
	return local(mux)
}

// send writes a page: the shell, with this title, introduction, and body.
func send(w http.ResponseWriter, title, intro, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; img-src data:; frame-ancestors 'none'")
	_, _ = strings.NewReplacer("{{title}}", html.EscapeString(title), "{{intro}}", html.EscapeString(intro), "{{body}}", body).WriteString(w, page)
}

// frame puts a scene's own part between the current step and the log.
func frame(scene string, menu bool) string {
	back := ""
	if menu {
		back = `<a href="/">All stories</a>`
	}
	return strings.NewReplacer("{{back}}", back, "{{scene}}", scene).Replace(stageHTML)
}

// local refuses requests that name another host. A website could otherwise point
// its own name at this computer and press the buttons.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if host != "localhost" && net.ParseIP(host) == nil {
			http.Error(w, "open this page by its IP address or localhost", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
