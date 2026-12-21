rule TrainingNotice {
    strings:
        $notice = "training notice" nocase
    condition:
        $notice
}
