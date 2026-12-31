package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrMaybeUpgraded is in the error of an upgrade that failed while it was saved, or after that: the file has the earlier
// layout or this PriFly's, whole in both cases. Upgrading it again finishes, or finds nothing to do.
var ErrMaybeUpgraded = errors.New("the upgrade may be saved: upgrade again to know")

// Upgrade brings the database at path, whose layout an earlier PriFly made, to this PriFly's, and returns the IDs of the
// migrations that it applied: none if the layout is this one already. All of them are applied in one transaction. An
// error without ErrMaybeUpgraded means that the file has the earlier layout still, which only the earlier PriFly opens. The
// context can stop an upgrade until it is saved, and not from then on. After a kill, upgrade again. Whoever calls it has
// published the recovery point before, and gives it a restored copy or a database that nothing else uses.
//
// It refuses, before it changes anything: a file that another connection has open, a damaged row, another Factory's
// database, a layout that is not exactly what its own migrations make, and migrations that are not the first ones of this
// PriFly's, in order and with the same contents. So it never goes back to an earlier layout. It commits only if the result
// is exactly this PriFly's layout.
func Upgrade(ctx context.Context, path, factory, factoryVersion string, now func() time.Time) ([]string, error) {
	p, err := approved()
	if err != nil {
		return nil, err
	}
	return p.upgrade(ctx, path, factory, factoryVersion, now)
}

func (p profile) upgrade(ctx context.Context, path, factory, factoryVersion string, now func() time.Time) (applied []string, err error) {
	saving := false
	defer func() {
		if err != nil && saving {
			err = fmt.Errorf("%w: %w", ErrMaybeUpgraded, err)
		}
		if err != nil {
			applied, err = nil, fmt.Errorf("upgrade database %q: %w", path, err)
		}
	}()
	if factoryVersion == "" {
		return nil, errors.New("the Factory version is empty")
	}
	if err := p.checkDriver(); err != nil {
		return nil, err
	}
	p.settings += "&_pragma=locking_mode(EXCLUSIVE)" // no other connection has the file open, or can open it
	db, err := p.connect(path, "rw", "wal")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	recorded, err := readLedger(ctx, conn)
	if err == nil {
		err = orderedPrefix(recorded, p.lineage)
	}
	if err == nil && len(recorded) == 0 {
		err = errors.New("it holds no layout")
	}
	if err == nil {
		err = sound(ctx, conn)
	}
	if err == nil {
		_, err = checkObjects(ctx, conn, p.lineage[:len(recorded)])
	}
	if err != nil {
		return nil, err
	}
	var id string
	if err := conn.QueryRowContext(ctx, "SELECT id FROM factory_identity").Scan(&id); err != nil || id != factory {
		return nil, fmt.Errorf("it is Factory %q's (%v), not %q's", id, err, factory)
	}
	pending := p.lineage[len(recorded):]
	for _, m := range pending {
		applied = append(applied, m.ID)
	}
	return applied, applyInOne(ctx, conn, pending, factoryVersion, now, func() error {
		if _, err := checkObjects(ctx, conn, p.lineage); err != nil {
			return err
		}
		err := sound(ctx, conn)
		p.identity()
		saving = err == nil
		return err
	})
}
