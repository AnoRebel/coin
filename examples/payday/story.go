package main

import (
	"context"
	"fmt"
	"time"
)

// story plays the whole month and checks the result at every step. The page lets
// you do the same by hand.
func (a *app) story(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	shown := 0
	step := func(err error) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		for ; shown < len(a.log); shown++ {
			fmt.Printf("\n%s: %s\n  %s\n", a.log[shown].Who, a.log[shown].Title, a.log[shown].Text)
		}
		return err
	}
	settled := func() error {
		return a.until(ctx, func(s state) bool {
			for _, p := range s.Payments {
				if p.Status == "sent" {
					return false
				}
			}
			return true
		})
	}
	// The deposit is too small on purpose: the last payment cannot be made.
	for _, do := range []func() error{
		func() error { return a.fund(ctx, "11000") },
		func() error { return a.submit(nil) },
		func() error { return a.approve(ctx) },
		settled,
		func() error { return a.expect(ctx, 5, 720_00) },
		func() error { return a.fund(ctx, "2000") },
		a.retry,
		func() error { return a.submit(nil) },
		func() error { return a.approve(ctx) },
		settled,
		func() error { return a.expect(ctx, 6, 820_00) },
		func() error { _, err := a.openPayslip(ctx, "neema"); return err },
		func() error { return a.sendBack(ctx, "neema", "150") },
		func() error {
			return a.until(ctx, func(s state) bool { return s.Payments[2].Returned > 0 })
		},
		func() error { return a.expect(ctx, 6, 970_00) },
	} {
		if err := step(do()); err != nil {
			return err
		}
	}
	fmt.Println("\nEveryone was paid once, and the books match the ledger.")
	return nil
}

func (a *app) until(ctx context.Context, done func(state) bool) error {
	for {
		s, err := a.view(ctx)
		if err != nil {
			return err
		}
		if done(s) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// expect compares the ledger with what this point of the story should show.
func (a *app) expect(ctx context.Context, paid int, company uint64) error {
	s, err := a.view(ctx)
	if err != nil {
		return err
	}
	for _, p := range s.Payments {
		if p.Status != "paid" {
			continue
		}
		paid--
		if s.Balances[p.ID] != p.Cents-p.Returned {
			return fmt.Errorf("%s holds %s", p.Name, money(s.Balances[p.ID]))
		}
	}
	if paid != 0 || s.Balances["company"] != company || s.Expected != company {
		return fmt.Errorf("the company holds %s and expected %s: %+v", money(s.Balances["company"]), money(company), s.Payments)
	}
	return nil
}
