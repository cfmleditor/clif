package jdwp

// Event is one event from a composite event packet. Which fields are set
// depends on Kind.
type Event struct {
	Signature     string
	Location      Location
	CatchLocation Location
	Thread        ThreadID
	Exception     ObjectID
	TypeID        ReferenceTypeID
	RequestID     int32
	Status        int32
	Kind          byte
}

// EventSet is a composite event: the events share one suspend policy, and
// the VM suspended (per that policy) once for the whole set.
type EventSet struct {
	Events        []Event
	SuspendPolicy byte
}

func (c *Conn) parseEvents(body []byte) (*EventSet, error) {
	d := &decoder{b: body, ids: &c.ids}
	es := &EventSet{SuspendPolicy: d.u8()}
	n := d.count()

	for i := 0; i < n && d.err == nil; i++ {
		ev := Event{Kind: d.u8(), RequestID: d.i32()}
		if d.err != nil {
			return nil, d.err
		}

		known := parseEventBody(d, &ev)

		es.Events = append(es.Events, ev)

		if !known {
			// An unrequested kind: its layout is unknown, so stop here.
			return es, nil
		}
	}

	return es, d.err
}

func parseEventBody(d *decoder, ev *Event) bool {
	switch ev.Kind {
	case EventVMStart, EventThreadStart, EventThreadDeath:
		ev.Thread = d.obj()
	case EventSingleStep, EventBreakpoint, EventMethodEntry, EventMethodExit:
		ev.Thread = d.obj()
		ev.Location = d.location()
	case EventException:
		ev.Thread = d.obj()
		ev.Location = d.location()
		d.u8()
		ev.Exception = d.obj()
		ev.CatchLocation = d.location()
	case EventClassPrepare:
		ev.Thread = d.obj()
		d.u8()
		ev.TypeID = d.refType()
		ev.Signature = d.str()
		ev.Status = d.i32()
	case EventClassUnload:
		ev.Signature = d.str()
	case EventVMDeath:
	default:
		return false
	}

	return true
}
