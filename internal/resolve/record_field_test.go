package resolve

import "testing"

func TestCollectionRecordField(t *testing.T) {
	t.Run("resolves task and future fields on getter-returned struct record", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"ScheduledFuture.cfc": `component {
	boolean function cancel( boolean mayInterruptIfRunning = true ) { return true; }
}`,
			"ScheduledTask.cfc": `component {
	ScheduledFuture function start() { return new ScheduledFuture(); }
	boolean function isDisabled() { return false; }
}`,
			"Scheduler.cfc": `component {
	function init() {
		variables.tasks = {};
		return this;
	}

	ScheduledTask function task( required name ) {
		var oTask = unknownFactory.build();
		variables.tasks[ arguments.name ] = {
			"name": arguments.name,
			"task": oTask,
			"future": ""
		};
		return oTask;
	}

	struct function getTaskRecord( required name ) {
		return variables.tasks[ arguments.name ];
	}

	function startTask( required name ) {
		var taskRecord = getTaskRecord( arguments.name );
		if ( taskRecord.task.isDisabled() ) {
			return taskRecord;
		}
		taskRecord.future = taskRecord.task.start();
		taskRecord.task.notAMethod();
		return taskRecord;
	}

	function removeTask( required name ) {
		var taskRecord = getTaskRecord( arguments.name );
		if ( isObject( taskRecord.future ) ) {
			taskRecord.future.cancel( true );
			taskRecord.future.nope();
		}
	}
}`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Scheduler.cfc"), map[string]string{
			"taskRecord.task.isDisabled": "",
			"taskRecord.task.start":      "",
			"taskRecord.task.notAMethod": "method 'notAMethod' not found in ScheduledTask",
			"taskRecord.future.cancel":   "",
			"taskRecord.future.nope":     "method 'nope' not found in ScheduledFuture",
		})
	})

	t.Run("conflicting record field writes stay unresolved", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"Alpha.cfc": `component { function ping() {} }`,
			"Beta.cfc":  `component { function pong() {} }`,
			"Registry.cfc": `component {
	function addAlpha( required name ) {
		var item = new Alpha();
		variables.items[ arguments.name ] = { "obj": item };
	}
	function addBeta( required name ) {
		var item = new Beta();
		variables.items[ arguments.name ] = { "obj": item };
	}
	function useItem( required name ) {
		var rec = variables.items[ arguments.name ];
		rec.obj.ping();
	}
}`,
		})

		expectReasons(t, reasonsWith(t, &Resolver{}, dir, "Registry.cfc"), map[string]string{
			"rec.obj.ping": "variable 'rec.obj' has no component ref",
		})
	})
}
